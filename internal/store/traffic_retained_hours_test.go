package store

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
)

func retainedHoursFixture(t *testing.T) (*Store, Node, Node, time.Time) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	a, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "traffic hours"})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "traffic destination"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tier := range []int{60, 300} {
		for second := 0; second < 4*3600; second += tier {
			if _, err := s.db.Exec(`INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,?,?,?,?)`, a.ID, tier, formatTime(base.Add(time.Duration(second)*time.Second)), int64(math.MaxInt64), int64(math.MaxInt64-1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, at := range []string{"2026-01-01T00:00:00.1Z", "2026-01-01T01:01:00+01:00", "2026-01-01T00:00:00,2Z", "2026-01-01T00:00:01Z"} {
		if _, err := s.db.Exec(`INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,-7,12)`, a.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	for drainRetainedHours(t, s, 128) {
	}
	return s, a, b, base
}

func checkRetainedHours(t *testing.T, s *Store, node string, base time.Time) {
	t.Helper()
	ctx := context.Background()
	for _, bucket := range []int{1, 59, 60, 900, 3600, 43200, 86400} {
		for _, edge := range []time.Duration{0, time.Nanosecond, 61*time.Second + time.Nanosecond} {
			for _, admin := range []bool{false, true} {
				start, end := base.Add(edge), base.Add(4*time.Hour-time.Nanosecond)
				want, e1 := s.previousRetainedTrafficHistoryRange(ctx, node, start, end, bucket, admin)
				got, e2 := s.trafficHistoryRange(ctx, node, start, end, bucket, admin)
				if (e1 == nil) != (e2 == nil) || (e1 == nil && !reflect.DeepEqual(want, got)) {
					t.Fatal("retained cache changed full traffic result", bucket, edge, admin, e1, e2)
				}
			}
		}
	}
}

func drainRetainedHours(t *testing.T, s *Store, limit int) bool {
	t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	more, err := refreshTrafficRetainedHours(ctx, tx, limit)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return more
}

func TestTrafficRetainedHoursWindowsAndMutations(t *testing.T) {
	s, a, b, base := retainedHoursFixture(t)
	checkRetainedHours(t, s, a.ID, base)
	for _, hidden := range []bool{true, false} {
		if _, err := s.db.Exec(`UPDATE nodes SET hidden=? WHERE id=?`, hidden, a.ID); err != nil {
			t.Fatal(err)
		}
		checkRetainedHours(t, s, a.ID, base)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE traffic_rollups SET rx_bytes=-10,tx_bytes=91 WHERE node_id=? AND bucket_at=?`, []any{a.ID, formatTime(base.Add(time.Hour))}},
		{`UPDATE traffic_rollups SET bucket_at=? WHERE node_id=? AND bucket_seconds=60 AND bucket_at=?`, []any{formatTime(base.Add(4 * time.Hour)), a.ID, formatTime(base.Add(2 * time.Hour))}},
		{`UPDATE traffic_rollups SET node_id=? WHERE node_id=? AND bucket_seconds=300 AND bucket_at=?`, []any{b.ID, a.ID, formatTime(base.Add(3 * time.Hour))}},
		{`INSERT OR REPLACE INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,7,13)`, []any{a.ID, formatTime(base.Add(time.Hour))}},
		{`INSERT OR IGNORE INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,999,111)`, []any{a.ID, formatTime(base.Add(time.Hour))}},
		{`DELETE FROM traffic_rollups WHERE node_id=? AND bucket_at=?`, []any{a.ID, formatTime(base.Add(time.Hour))}},
	} {
		if _, err := s.db.Exec(statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
		checkRetainedHours(t, s, a.ID, base)
		checkRetainedHours(t, s, b.ID, base)
		for drainRetainedHours(t, s, 1) {
			checkRetainedHours(t, s, a.ID, base)
			checkRetainedHours(t, s, b.ID, base)
		}
		checkRetainedHours(t, s, a.ID, base)
		checkRetainedHours(t, s, b.ID, base)
	}
	var invalid int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours WHERE rx_low NOT BETWEEN 0 AND 4294967295 OR rx_high NOT BETWEEN 0 AND 4294967295 OR tx_low NOT BETWEEN 0 AND 4294967295 OR tx_high NOT BETWEEN 0 AND 4294967295`).Scan(&invalid); err != nil || invalid != 0 {
		t.Fatal("limb bound lost", invalid, err)
	}
}

func TestTrafficRetainedHoursRollbackInvalidReplacementAndNodeDeletion(t *testing.T) {
	s, a, _, base := retainedHoursFixture(t)
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE traffic_rollups SET rx_bytes=17 WHERE node_id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkRetainedHours(t, s, a.ID, base)
	if _, err := s.db.Exec(`UPDATE traffic_rollups SET rx_bytes=37 WHERE node_id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_traffic_hour_refresh BEFORE INSERT ON traffic_history_hours BEGIN SELECT RAISE(ABORT,'synthetic refresh failure'); END`); err != nil {
		t.Fatal(err)
	}
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := refreshTrafficRetainedHours(ctx, tx, 128); err == nil {
		t.Fatal("refresh failure hidden")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkRetainedHours(t, s, a.ID, base)
	if _, err := s.db.Exec(`DROP TRIGGER reject_traffic_hour_refresh`); err != nil {
		t.Fatal(err)
	}
	for drainRetainedHours(t, s, 128) {
	}
	// OR REPLACE must invalidate an old valid hour even when NEW has bad types.
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,1.25,2)`, a.ID, formatTime(base)); err != nil {
		t.Fatal(err)
	}
	checkRetainedHours(t, s, a.ID, base)
	for drainRetainedHours(t, s, 128) {
	}
	checkRetainedHours(t, s, a.ID, base)
	args, _ := historyQueryArgs(a.ID, base, base.Add(4*time.Hour), 3600, false)
	read, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accumulateTrafficRetainedHours(ctx, read, args, base, base.Add(4*time.Hour), 3600, map[int64]trafficSample{}); err == nil {
		t.Fatal("non-integer legacy error hidden")
	}
	read.Rollback()
	if _, err := s.db.Exec(`DELETE FROM traffic_rollups WHERE typeof(rx_bytes)!='integer'`); err != nil {
		t.Fatal(err)
	}
	checkRetainedHours(t, s, a.ID, base)
	for drainRetainedHours(t, s, 128) {
	}
	checkRetainedHours(t, s, a.ID, base)
	if _, err := s.db.Exec(`DELETE FROM nodes WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	for drainRetainedHours(t, s, 128) {
	}
	checkRetainedHours(t, s, a.ID, base)
	var count int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM traffic_history_hours WHERE node_id=?)+(SELECT COUNT(*) FROM traffic_history_hours_dirty WHERE node_id=?)`, a.ID, a.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("deleted-node tombstone not drained", count, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.TrafficHistoryRange(canceled, a.ID, base, base.Add(4*time.Hour), 3600); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled request not preserved", err)
	}
}
