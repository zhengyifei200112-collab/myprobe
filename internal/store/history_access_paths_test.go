package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func historyAccessPlan(t *testing.T, s *Store, query string, args []any) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return details
}

// Assert the actual access path, not an unstable duration on CI hardware.
func TestHistoryAccessPathsAvoidSortAndRetainedLookups(t *testing.T) {
	s, node, _ := historyFixture(t)
	end := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	for _, span := range []time.Duration{time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour} {
		start := end.Add(-span)
		args, err := historyQueryArgs(node.ID, start, end, 3600, false)
		if err != nil {
			t.Fatal(err)
		}
		metricQuery, metricArgs := metricHistoryReadQuery(start, end, 3600, args)
		for _, entry := range []struct {
			query, index string
			args         []any
		}{
			{metricQuery, "idx_metric_rollups_history_cover", metricArgs},
			{trafficHistoryRollupQuery, "idx_traffic_rollups_history_cover", args},
		} {
			plan := historyAccessPlan(t, s, entry.query, entry.args)
			covered := false
			for _, detail := range plan {
				if strings.Contains(detail, "USING COVERING INDEX "+entry.index) && strings.Contains(detail, "node_id=? AND bucket_seconds=? AND bucket_at>?") {
					covered = true
				}
			}
			if !covered {
				t.Fatalf("retained history still needs payload table lookups:\n%s", strings.Join(plan, "\n"))
			}
		}
		plan := historyAccessPlan(t, s, trafficHistoryRangeQuery, args)
		ordered := false
		for _, detail := range plan {
			if strings.Contains(detail, "idx_metric_samples_traffic_history_cover") && strings.Contains(detail, "node_id=? AND captured_sort_ns>?") {
				ordered = true
			}
			if strings.Contains(detail, "TEMP B-TREE") {
				t.Fatalf("canonical traffic still sorts its equal-time keys:\n%s", strings.Join(plan, "\n"))
			}
		}
		if !ordered {
			t.Fatalf("traffic does not use its bounded ordered access path:\n%s", strings.Join(plan, "\n"))
		}
	}
}

func TestTrafficHistoryAccessPathPreservesLegacyOrder(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	for _, at := range []string{"2026-01-01T00:00:00,1Z", "2026-01-01T00:00:00.100+00:00", "2026-01-01T01:00:00.1+01:00"} {
		if _, err := s.db.Exec(`INSERT INTO metric_samples(node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,?,0,0,0,0,0,0,0,12,24,'{}')`, node.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	args, err := historyQueryArgs(node.ID, base.Add(-24*time.Hour), base.Add(24*time.Hour), 3600, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{trafficHistoryRangeQuery, trafficHistoryLegacyOrderQuery} {
		previous := strings.ReplaceAll(query, "INDEXED BY idx_metric_samples_traffic_history_cover", "INDEXED BY idx_metric_samples_history_cover")
		if previous == query {
			t.Fatal("traffic reference did not select its previous access path")
		}
		if !reflect.DeepEqual(rawHistoryRows(t, s, query, args...), rawHistoryRows(t, s, previous, args...)) {
			t.Fatal("new traffic access path changed equivalent timestamps, equal-time identity order or counters")
		}
	}
}

func TestHistoryAccessPathMigrationRollbackAndExistingRows(t *testing.T) {
	s, node, base := rawCoveringFixture(t)
	ctx := context.Background()
	args, err := historyQueryArgs(node.ID, base.Add(-time.Hour), base.Add(time.Hour), 3600, false)
	if err != nil {
		t.Fatal(err)
	}
	previousRaw := strings.ReplaceAll(trafficHistoryRangeQuery, "INDEXED BY idx_metric_samples_traffic_history_cover", "INDEXED BY idx_metric_samples_history_cover")
	wantRaw := rawHistoryRows(t, s, previousRaw, args...)
	wantMetrics := rawHistoryRows(t, s, metricHistoryQuery, args...)
	indexes := []string{"idx_metric_samples_traffic_history_cover", "idx_metric_rollups_history_cover", "idx_traffic_rollups_history_cover"}
	for _, index := range indexes {
		if _, err := s.db.ExecContext(ctx, "DROP INDEX IF EXISTS "+index); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version='054_history_access_paths.sql'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TRIGGER reject054 BEFORE INSERT ON schema_migrations WHEN NEW.version='054_history_access_paths.sql' BEGIN SELECT RAISE(ABORT,'synthetic receipt failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("failed index/receipt transaction reported success")
	}
	for _, index := range indexes {
		assertCount(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE name='"+index+"'", 0)
	}
	assertCount(t, s, "SELECT COUNT(*) FROM schema_migrations WHERE version='054_history_access_paths.sql'", 0)
	if !reflect.DeepEqual(rawHistoryRows(t, s, previousRaw, args...), wantRaw) || !reflect.DeepEqual(rawHistoryRows(t, s, metricHistoryQuery, args...), wantMetrics) {
		t.Fatal("rolled-back access-path migration changed existing values")
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER reject054"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	assertCount(t, s, "SELECT COUNT(*) FROM schema_migrations WHERE version='054_history_access_paths.sql'", 1)
	if !reflect.DeepEqual(rawHistoryRows(t, s, trafficHistoryRangeQuery, args...), wantRaw) || !reflect.DeepEqual(rawHistoryRows(t, s, metricHistoryQuery, args...), wantMetrics) {
		t.Fatal("index upgrade changed existing counter order or aggregates")
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE metric_samples SET net_rx_total=net_rx_total+1 WHERE node_id=?", node.ID); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rawHistoryRows(t, s, trafficHistoryRangeQuery, args...), rawHistoryRows(t, s, previousRaw, args...)) {
		t.Fatal("traffic index did not track counter updates")
	}
}
