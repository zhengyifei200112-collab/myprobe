package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestTrafficRetainedHoursMigrationPopulatedRollback(t *testing.T) {
	s, node, _, base := retainedHoursFixture(t)
	ctx := context.Background()
	want, err := s.previousRetainedTrafficHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600, false)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type='trigger' AND name LIKE 'traffic_history_hours_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var triggers []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		triggers = append(triggers, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if len(triggers) != 4 {
		t.Fatal("invalidation trigger set incomplete", triggers)
	}
	for _, name := range triggers {
		if _, err := s.db.Exec(`DROP TRIGGER ` + name); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{`DROP TABLE traffic_history_hours_dirty`, `DROP TABLE traffic_history_hours`, `DROP INDEX idx_traffic_rollups_uncanonical_hours`, `DELETE FROM schema_migrations WHERE version='056_traffic_hour_dirty_seeks.sql'`, `DELETE FROM schema_migrations WHERE version='055_traffic_retained_hours.sql'`, `CREATE TRIGGER reject_traffic_hour_migration BEFORE INSERT ON schema_migrations WHEN NEW.version='055_traffic_retained_hours.sql' BEGIN SELECT RAISE(ABORT,'synthetic migration receipt failure'); END`} {
		if _, err := s.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("failed migration receipt reported success")
	}
	var remains int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('traffic_history_hours','traffic_history_hours_dirty','idx_traffic_rollups_uncanonical_hours') OR name LIKE 'traffic_history_hours_%'`).Scan(&remains); err != nil || remains != 0 {
		t.Fatal("migration DDL escaped rollback", remains, err)
	}
	previous, err := s.previousRetainedTrafficHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600, false)
	if err != nil || !reflect.DeepEqual(previous, want) {
		t.Fatal("failed migration changed authoritative traffic", err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_traffic_hour_migration`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.TrafficHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("populated migration changed values", err)
	}
	var dirty int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&dirty); err != nil || dirty != 0 {
		t.Fatal("backfill did not initialize clean derived state", dirty, err)
	}
}

func TestTrafficRetainedHoursDefaultAndFullRetentionRefresh(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "traffic retention queue"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for hour := 0; hour < 129; hour++ {
		if _, err := s.db.Exec(`INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,17,31)`, node.ID, formatTime(base.Add(time.Duration(hour)*time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	policy := DefaultRetentionPolicy()
	now := base.Add(130 * time.Hour)
	first, err := s.RetainHistory(ctx, now, policy)
	if err != nil {
		t.Fatal(err)
	}
	var dirty int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&dirty); err != nil || dirty != 1 || !first.More {
		t.Fatal("default batch lost the traffic refresh bound/continuation", dirty, first.More, err)
	}
	last, err := s.RetainHistory(ctx, now, policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&dirty); err != nil || dirty != 0 || last.More {
		t.Fatal("default refresh did not finish", dirty, last.More, err)
	}
	if _, err := s.db.Exec(`UPDATE traffic_rollups SET rx_bytes=41 WHERE node_id=?`, node.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyRetention(ctx, now, policy); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&dirty); err != nil || dirty != 0 {
		t.Fatal("full retention did not drain traffic hours", dirty, err)
	}
	want, err := s.previousRetainedTrafficHistoryRange(ctx, node.ID, base, now, 3600, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.TrafficHistoryRange(ctx, node.ID, base, now, 3600)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("retention changed traffic values", err)
	}
}
