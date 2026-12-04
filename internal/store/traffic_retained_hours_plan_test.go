package store

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func retainedHoursPlan(t *testing.T, s *Store, query string, args []any) []string {
	t.Helper()
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestTrafficRetainedHoursPlansAndRefreshBound(t *testing.T) {
	s, a, _, base := retainedHoursFixture(t)
	args, _ := historyQueryArgs(a.ID, base, base.Add(4*time.Hour), 3600, false)
	args = append(args, sql.Named("hours_start", base.Unix()), sql.Named("hours_end", base.Add(4*time.Hour).Unix()), sql.Named("hours_start_text", formatTime(base)), sql.Named("hours_end_text", formatTime(base.Add(4*time.Hour))))
	cache := strings.Join(retainedHoursPlan(t, s, trafficRetainedHourRead, args), "\n")
	source := strings.Join(retainedHoursPlan(t, s, trafficRetainedHourSource, args), "\n")
	if !strings.Contains(cache, "SEARCH h USING PRIMARY KEY (node_id=? AND hour_unix>?") || !strings.Contains(source, "idx_traffic_rollups_uncanonical_hours") || strings.Count(source, "idx_traffic_rollups_history_cover (node_id=? AND bucket_seconds=? AND bucket_at>?") != 3 {
		t.Fatal("retained-hour read lost bounded seeks", cache, source)
	}
	if _, err := s.db.Exec(`UPDATE traffic_rollups SET tx_bytes=31 WHERE node_id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	var before, after int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	more := drainRetainedHours(t, s, 1)
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != 4 || after != 3 || !more {
		t.Fatal("one-hour refresh bound not enforced", before, after, more)
	}
	checkRetainedHours(t, s, a.ID, base)
}

func TestTrafficRetainedHoursSelectedBounds(t *testing.T) {
	s, node, _, base := retainedHoursFixture(t)
	args, _ := historyQueryArgs(node.ID, base.Add(30*time.Minute), base.Add(3*time.Hour+30*time.Minute), 3600, false)
	args = append(args, sql.Named("hours_start", base.Add(time.Hour).Unix()), sql.Named("hours_end", base.Add(3*time.Hour).Unix()), sql.Named("hours_start_text", formatTime(base.Add(time.Hour))), sql.Named("hours_end_text", formatTime(base.Add(3*time.Hour))))
	for ordinal, query := range strings.Split(trafficRetainedHourSource, "UNION ALL") {
		parameters := map[int]string{}
		seen := map[string]bool{}
		for _, name := range regexp.MustCompile(`:[a-z_]+`).FindAllString(query, -1) {
			if !seen[name] {
				parameters[len(parameters)+1] = name
				seen[name] = true
			}
		}
		rows, err := s.db.Query("EXPLAIN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		register := map[int]string{}
		lower, upper := "", ""
		for rows.Next() {
			var addr, p1, p2, p3, p5 int
			var op string
			var p4, comment any
			if err := rows.Scan(&addr, &op, &p1, &p2, &p3, &p4, &p5, &comment); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if op == "Variable" {
				register[p2] = parameters[p1]
			}
			if op == "Copy" || op == "SCopy" {
				register[p2] = register[p1]
			}
			if fmt.Sprint(p4) == "3" && (op == "SeekGE" || op == "SeekGT") {
				lower = register[p3+2]
			}
			if fmt.Sprint(p4) == "3" && (op == "IdxGE" || op == "IdxGT") {
				upper = register[p3+2]
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
		switch ordinal {
		case 0:
			if lower != ":rollup_start" || upper != ":hours_start_text" {
				t.Fatalf("left edge selects broad bounds: lower=%s upper=%s", lower, upper)
			}
		case 1:
			if lower != ":hours_end_text" || upper != ":scan_end" {
				t.Fatalf("right edge selects broad bounds: lower=%s upper=%s", lower, upper)
			}
		case 2:
			if seen[":rollup_start"] || seen[":scan_end"] {
				t.Fatal("dirty-hour seek still competes with the full window")
			}
		case 3:
			if lower != ":rollup_start" || upper != ":scan_end" {
				t.Fatal("legacy fallback bounds changed", lower, upper)
			}
		default:
			t.Fatal("unexpected source partition")
		}
	}
}
