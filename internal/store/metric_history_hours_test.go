package store

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"
	"time"
)

func rebuildMetricHours(t *testing.T, s *Store, limit int) bool {
	t.Helper()
	ctx := context.Background()
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	more, e := refreshMetricHistoryHours(ctx, tx, limit)
	if e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	return more
}

func previousMetricHourPoints(t *testing.T, s *Store, node string, start, end time.Time, bucket int, admin bool) []MetricHistoryPoint {
	t.Helper()
	args, e := historyQueryArgs(node, start, end, bucket, admin)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := s.db.QueryContext(context.Background(), metricHistoryQuery, args...)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	out := make([]MetricHistoryPoint, 0)
	for rows.Next() {
		var p MetricHistoryPoint
		var unix int64
		if e = rows.Scan(&unix, &p.CPUPercent, &p.MemoryPercent, &p.DiskPercent, &p.RXBytesPerS, &p.TXBytesPerS); e != nil {
			t.Fatal(e)
		}
		p.Time = time.Unix(unix, 0).UTC()
		out = append(out, p)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out
}

func assertMetricHoursEqual(t *testing.T, got, want []MetricHistoryPoint) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("point count %d != %d", len(got), len(want))
	}
	for i, g := range got {
		w := want[i]
		if !g.Time.Equal(w.Time) {
			t.Fatalf("time %v != %v", g.Time, w.Time)
		}
		for j, a := range []float64{g.CPUPercent, g.MemoryPercent, g.DiskPercent, g.RXBytesPerS, g.TXBytesPerS} {
			b := []float64{w.CPUPercent, w.MemoryPercent, w.DiskPercent, w.RXBytesPerS, w.TXBytesPerS}[j]
			if math.Abs(a-b) > 1e-10*math.Max(1, math.Max(math.Abs(a), math.Abs(b))) {
				t.Fatalf("point %d value %d: %.17g != %.17g", i, j, a, b)
			}
		}
	}
}

func TestMetricHistoryHoursWindowsInvalidationAndAnchors(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	ctx := context.Background()
	for _, offset := range []time.Duration{time.Hour, time.Hour + time.Nanosecond, 2 * time.Hour, 3*time.Hour - 1} {
		at := base.Add(offset)
		if _, e := s.db.Exec(`INSERT INTO metric_samples(node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,?,23.1,17,31,19,37,1.1,2.2,100,200,'{}')`, node.ID, formatTime(at)); e != nil {
			t.Fatal(e)
		}
	}
	check := func() {
		t.Helper()
		for _, hidden := range []bool{false, true} {
			if _, e := s.db.Exec("UPDATE nodes SET hidden=? WHERE id=?", hidden, node.ID); e != nil {
				t.Fatal(e)
			}
			for _, admin := range []bool{false, true} {
				for _, w := range []struct {
					start, end time.Time
					bucket     int
				}{{base, base.Add(4 * time.Hour), 3600}, {base.Add(time.Nanosecond), base.Add(3*time.Hour - 1), 3600}, {base.Add(59 * time.Minute), base.Add(61 * time.Minute), 3600}, {base, base.Add(30 * 24 * time.Hour), 43200}, {base, base.Add(4 * time.Hour), 900}, {base, base.Add(48 * time.Hour), 86400}} {
					want := previousMetricHourPoints(t, s, node.ID, w.start, w.end, w.bucket, admin)
					got, e := s.metricHistoryRange(ctx, node.ID, w.start, w.end, w.bucket, admin)
					if e != nil {
						t.Fatal(e)
					}
					assertMetricHoursEqual(t, got, want)
				}
			}
		}
	}
	check()
	for rebuildMetricHours(t, s, 1) {
	}
	check()
	var anchor int64
	if e := s.db.QueryRow("SELECT id FROM metric_samples WHERE node_id=? ORDER BY id LIMIT 1", node.ID).Scan(&anchor); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`INSERT INTO history_retention_anchors(node_id,sample_id) VALUES(?,?)`, `UPDATE history_retention_anchors SET sample_id=NULL WHERE node_id=? AND ? IS NOT NULL`, `UPDATE history_retention_anchors SET sample_id=?2 WHERE node_id=?1`, `DELETE FROM history_retention_anchors WHERE node_id=? AND ? IS NOT NULL`} {
		if _, e := s.db.Exec(q, node.ID, anchor); e != nil {
			t.Fatal(e)
		}
		check()
		for rebuildMetricHours(t, s, 2) {
		}
		check()
	}
	if _, e := s.db.Exec(`UPDATE metric_samples SET captured_at=?,cpu_usage=41.3,memory_total=0,disk_total=0 WHERE id=?`, formatTime(base.Add(4*time.Hour)), anchor); e != nil {
		t.Fatal(e)
	}
	check()
	for rebuildMetricHours(t, s, 128) {
	}
	check()
	if _, e := s.db.Exec(`INSERT OR REPLACE INTO metric_samples(id,node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,?,?,51.7,0,0,0,0,0,0,0,0,'{}')`, anchor, node.ID, formatTime(base.Add(2*time.Hour))); e != nil {
		t.Fatal(e)
	}
	check()
	for rebuildMetricHours(t, s, 128) {
	}
	check()
	if _, e := s.db.Exec("DELETE FROM metric_samples WHERE id=?", anchor); e != nil {
		t.Fatal(e)
	}
	check()
	for rebuildMetricHours(t, s, 128) {
	}
	check()
}

func TestMetricHistoryHoursInvalidationRollbackAndDeletedNode(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	ctx := context.Background()
	for rebuildMetricHours(t, s, 128) {
	}
	want := previousMetricHourPoints(t, s, node.ID, base, base.Add(24*time.Hour), 3600, false)
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("UPDATE metric_samples SET cpu_usage=999 WHERE node_id=?", node.ID); e != nil {
		t.Fatal(e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	got, e := s.MetricHistoryRange(ctx, node.ID, base, base.Add(24*time.Hour), 3600)
	if e != nil {
		t.Fatal(e)
	}
	assertMetricHoursEqual(t, got, want)
	if _, e = s.db.Exec("UPDATE metric_samples SET cpu_usage=37 WHERE node_id=?", node.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`CREATE TRIGGER reject_metric_hour_refresh BEFORE INSERT ON metric_history_hours BEGIN SELECT RAISE(ABORT,'synthetic refresh failure'); END`); e != nil {
		t.Fatal(e)
	}
	tx, e = s.db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = refreshMetricHistoryHours(ctx, tx, 128); e == nil {
		t.Fatal("refresh failure hidden")
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	got, e = s.MetricHistoryRange(ctx, node.ID, base, base.Add(24*time.Hour), 3600)
	if e != nil {
		t.Fatal(e)
	}
	assertMetricHoursEqual(t, got, previousMetricHourPoints(t, s, node.ID, base, base.Add(24*time.Hour), 3600, false))
	if _, e = s.db.Exec("DROP TRIGGER reject_metric_hour_refresh"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("DELETE FROM nodes WHERE id=?", node.ID); e != nil {
		t.Fatal(e)
	}
	for rebuildMetricHours(t, s, 128) {
	}
	assertCount(t, s, "SELECT COUNT(*) FROM metric_history_hours WHERE node_id='"+node.ID+"'", 0)
	assertCount(t, s, "SELECT COUNT(*) FROM metric_history_hours_dirty WHERE node_id='"+node.ID+"'", 0)
}

func TestMetricHistoryHoursQueryUsesNarrowPendingHourSeek(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	args, e := historyQueryArgs(node.ID, base, base.Add(30*24*time.Hour), 3600, false)
	if e != nil {
		t.Fatal(e)
	}
	query, args := metricHistoryReadQuery(base, base.Add(30*24*time.Hour), 3600, args)
	rows, e := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if e = rows.Scan(&id, &parent, &unused, &detail); e != nil {
			t.Fatal(e)
		}
		plan = append(plan, detail)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	joined := strings.Join(plan, "\n")
	for _, expected := range []string{"SEARCH h USING PRIMARY KEY (node_id=? AND hour_unix>? AND hour_unix<?)", "SEARCH d USING PRIMARY KEY (node_id=? AND hour_unix>? AND hour_unix<?)", "SEARCH m USING INDEX idx_metric_samples_history_cover (node_id=? AND captured_sort_ns>? AND captured_sort_ns<?)", "idx_metric_samples_uncanonical_history"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("missing bounded hour access %q:\n%s", expected, joined)
		}
	}
	if !strings.Contains(query, "d.hour_unix+3600") {
		t.Fatal("pending read lost its one-hour upper bound")
	}
}

func TestMetricHistoryHoursMigrationPopulatedRollback(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	ctx := context.Background()
	want := previousMetricHourPoints(t, s, node.ID, base, base.Add(24*time.Hour), 3600, false)
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type='trigger' AND name LIKE 'metric_history_hours_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var triggers []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		triggers = append(triggers, name)
	}
	rows.Close()
	for _, name := range triggers {
		if _, err := s.db.Exec(`DROP TRIGGER ` + name); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{`DROP INDEX idx_metric_samples_uncanonical_history`, `DROP TABLE metric_history_hours`, `DROP TABLE metric_history_hours_dirty`, `DELETE FROM schema_migrations WHERE version='053_metric_history_hours.sql'`, `CREATE TRIGGER reject_metric_migration BEFORE INSERT ON schema_migrations WHEN NEW.version='053_metric_history_hours.sql' BEGIN SELECT RAISE(ABORT,'synthetic migration failure'); END`} {
		if _, err := s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("migration receipt failure hidden")
	}
	assertCount(t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('metric_history_hours','metric_history_hours_dirty','idx_metric_samples_uncanonical_history')`, 0)
	assertMetricHoursEqual(t, previousMetricHourPoints(t, s, node.ID, base, base.Add(24*time.Hour), 3600, false), want)
	if _, err := s.db.Exec(`DROP TRIGGER reject_metric_migration`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal("idempotent migration", err)
	}
	got, err := s.MetricHistoryRange(ctx, node.ID, base, base.Add(24*time.Hour), 3600)
	if err != nil {
		t.Fatal(err)
	}
	assertMetricHoursEqual(t, got, want)
	assertCount(t, s, `SELECT COUNT(*) FROM metric_history_hours_dirty`, 0)
}

func TestMetricHistoryHoursKeepInvalidPrefixErrorAndCancelledRefresh(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	for rebuildMetricHours(t, s, 128) {
	}
	if _, err := s.db.Exec(`INSERT INTO metric_samples(node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,'2026-01-01T0x:00:00Z',1,0,0,0,0,0,0,0,0,'{}')`, node.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetricHistoryRange(context.Background(), node.ID, base, base.Add(24*time.Hour), 3600); err == nil {
		t.Fatal("invalid source timestamp was silently dropped by summaries")
	}
	if _, err := s.db.Exec(`DELETE FROM metric_samples WHERE captured_at='2026-01-01T0x:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE metric_samples SET cpu_usage=19 WHERE node_id=?`, node.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = refreshMetricHistoryHours(ctx, tx, 128); err == nil {
		t.Fatal("cancelled refresh accepted")
	}
	if err = tx.Rollback(); err != nil && err != sql.ErrTxDone {
		t.Fatal(err)
	}
	got, err := s.MetricHistoryRange(context.Background(), node.ID, base, base.Add(24*time.Hour), 3600)
	if err != nil {
		t.Fatal(err)
	}
	assertMetricHoursEqual(t, got, previousMetricHourPoints(t, s, node.ID, base, base.Add(24*time.Hour), 3600, false))
}

func TestMetricHistoryHoursAnchorReplaceInvalidatesBothConflicts(t *testing.T) {
	s, a, _ := historyFixture(t)
	ctx := context.Background()
	b, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "second anchor"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]int64, 2)
	for i, node := range []Node{a, b} {
		r, err := s.db.Exec(`INSERT INTO metric_samples(node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,?,17,0,0,0,0,0,0,0,0,'{}')`, node.ID, formatTime(base.Add(time.Duration(i)*time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		ids[i], err = r.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO history_retention_anchors VALUES(?,?)`, node.ID, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	for rebuildMetricHours(t, s, 128) {
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO history_retention_anchors VALUES(?,?)`, a.ID, ids[1]); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		for _, node := range []Node{a, b} {
			got, err := s.MetricHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600)
			if err != nil {
				t.Fatal(err)
			}
			want := previousMetricHourPoints(t, s, node.ID, base, base.Add(4*time.Hour), 3600, false)
			assertMetricHoursEqual(t, got, want)
			if len(got) != 1 {
				t.Fatal("replacement left a stale excluded anchor", node.ID, got)
			}
		}
		for rebuildMetricHours(t, s, 128) {
		}
	}
}
