package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func checkTrafficDirtyMembershipSeeks(t *testing.T, s *Store, node string, at time.Time) {
	t.Helper()
	var dirtyRoot int
	if err := s.db.QueryRow(`SELECT rootpage FROM sqlite_master WHERE name='traffic_history_hours_dirty'`).Scan(&dirtyRoot); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, query string
		args        []any
		guards      int
	}{
		{"insert", `INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,?,7,13)`, []any{node, formatTime(at)}, 1},
		{"delete", `DELETE FROM traffic_rollups WHERE node_id=? AND bucket_seconds=60 AND bucket_at=?`, []any{node, formatTime(at)}, 1},
		{"update", `UPDATE traffic_rollups SET bucket_at=? WHERE node_id=? AND bucket_seconds=60 AND bucket_at=?`, []any{formatTime(at.Add(time.Hour)), node, formatTime(at)}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows, err := s.db.Query("EXPLAIN "+test.query, test.args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			guards, seeks := 0, 0
			guard := false
			cursors := map[int]bool{}
			for rows.Next() {
				var addr, p1, p2, p3, p5 int
				var opcode string
				var p4, comment any
				if err := rows.Scan(&addr, &opcode, &p1, &p2, &p3, &p4, &p5, &comment); err != nil {
					t.Fatal(err)
				}
				if opcode == "Init" && addr == 0 {
					guard = strings.HasPrefix(fmt.Sprint(p4), "-- TRIGGER traffic_history_hours_")
					cursors = map[int]bool{}
					if guard {
						guards++
					}
				}
				if !guard {
					continue
				}
				if opcode == "OpenRead" && p2 == dirtyRoot && p3 == 0 {
					cursors[p1] = true
				}
				if cursors[p1] {
					if opcode == "Rewind" || opcode == "Next" {
						t.Errorf("dirty membership scans the queue: %s cursor %d in invalidation trigger", opcode, p1)
					}
					if opcode == "SeekGE" {
						seeks++
					}
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if guards != test.guards || seeks != test.guards {
				t.Errorf("expected one bounded dirty membership seek per guard; guards=%d seeks=%d want=%d", guards, seeks, test.guards)
			}
		})
	}
}

func TestTrafficDirtyMembershipBoundedSeeks(t *testing.T) {
	s, node, _, base := retainedHoursFixture(t)
	checkTrafficDirtyMembershipSeeks(t, s, node.ID, base)
}

func TestTrafficDirtyMembershipMigrationRollbackAndExistingState(t *testing.T) {
	s, node, _, base := retainedHoursFixture(t)
	ctx := context.Background()
	previous, err := migrations.ReadFile("migrations/055_traffic_retained_hours.sql")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(previous), "CREATE TRIGGER traffic_history_hours_insert")
	if start < 0 {
		t.Fatal("old production trigger boundary missing")
	}
	for _, name := range []string{"insert", "delete", "update_old", "update_new"} {
		if _, err := s.db.Exec("DROP TRIGGER traffic_history_hours_" + name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(string(previous[start:])); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM schema_migrations WHERE version='056_traffic_hour_dirty_seeks.sql'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE traffic_rollups SET tx_bytes=31 WHERE node_id=? AND bucket_at=?`, node.ID, formatTime(base)); err != nil {
		t.Fatal(err)
	}
	want, err := s.previousRetainedTrafficHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600, false)
	if err != nil {
		t.Fatal(err)
	}
	counts := func() (int, int) {
		var cache, dirty int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours`).Scan(&cache); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&dirty); err != nil {
			t.Fatal(err)
		}
		return cache, dirty
	}
	cache, dirty := counts()
	if cache != 3 || dirty != 1 {
		t.Fatal("populated old state required", cache, dirty)
	}
	verify := func(bounded bool) {
		t.Helper()
		a, b := counts()
		if a != cache || b != dirty {
			t.Fatal("trigger-only migration changed derived state", a, b)
		}
		var receipt int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version='056_traffic_hour_dirty_seeks.sql'`).Scan(&receipt); err != nil {
			t.Fatal(err)
		}
		if (receipt == 1) != bounded {
			t.Fatal("incorrect atomic receipt", receipt, bounded)
		}
		rows, err := s.db.Query(`SELECT sql FROM sqlite_master WHERE type='trigger' AND name LIKE 'traffic_history_hours_%'`)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if bounded != strings.Contains(text, "WHERE NOT EXISTS(SELECT 1 FROM traffic_history_hours_dirty") {
				rows.Close()
				t.Fatal("trigger definitions escaped migration transaction")
			}
			n++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if n != 4 {
			t.Fatal(n)
		}
		got, err := s.TrafficHistoryRange(ctx, node.ID, base, base.Add(4*time.Hour), 3600)
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatal("migration changed exact return", err)
		}
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_dirty_seek_receipt BEFORE INSERT ON schema_migrations WHEN NEW.version='056_traffic_hour_dirty_seeks.sql' BEGIN SELECT RAISE(ABORT,'synthetic receipt failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("receipt rejection hidden")
	}
	verify(false)
	if _, err := s.db.Exec(`DROP TRIGGER reject_dirty_seek_receipt`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		verify(true)
	}
	checkTrafficDirtyMembershipSeeks(t, s, node.ID, base)
	checkRetainedHours(t, s, node.ID, base)
	for drainRetainedHours(t, s, 1) {
	}
	checkRetainedHours(t, s, node.ID, base)
}
