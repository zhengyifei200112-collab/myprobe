package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestTrafficRetainedHoursSourceAndCacheShareSnapshot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic-hours-snapshot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "traffic snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := base.Add(4 * time.Hour)
	if _, err := s.db.Exec(`INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,11,13)`, node.ID, formatTime(base.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	for drainRetainedHours(t, s, 128) {
	}
	read, err := s.historyQueryDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Rollback()
	var count int
	if err := read.QueryRowContext(ctx, `SELECT COUNT(*) FROM traffic_history_hours`).Scan(&count); err != nil || count != 1 {
		t.Fatal("initial snapshot unavailable", count, err)
	}
	check := func(tx *sql.Tx, want uint64) {
		t.Helper()
		args, err := historyQueryArgs(node.ID, base, end, 3600, false)
		if err != nil {
			t.Fatal(err)
		}
		deltas := map[int64]trafficSample{}
		if err := accumulateTrafficRetainedHours(ctx, tx, args, base, end, 3600, deltas); err != nil {
			t.Fatal(err)
		}
		got := trafficHistoryPoints(deltas)
		if len(got) != 1 || got[0].RXBytes != want || got[0].TXBytes != 13 {
			t.Fatal("source/cache snapshot mixed", got, want)
		}
	}
	if _, err := s.db.Exec(`UPDATE traffic_rollups SET rx_bytes=37 WHERE node_id=?`, node.ID); err != nil {
		t.Fatal(err)
	}
	check(read, 11)
	current, err := s.historyQueryDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(current, 37)
	if err := current.Commit(); err != nil {
		t.Fatal(err)
	}
	for drainRetainedHours(t, s, 128) {
	}
	check(read, 11)
	if err := read.Commit(); err != nil {
		t.Fatal(err)
	}
	points, err := s.TrafficHistoryRange(ctx, node.ID, base, end, 3600)
	if err != nil || len(points) != 1 || points[0].RXBytes != 37 {
		t.Fatal("fresh committed cache differs", points, err)
	}
}
