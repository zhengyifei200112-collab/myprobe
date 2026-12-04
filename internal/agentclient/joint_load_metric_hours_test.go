package agentclient

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

// Include the derived read state in SQL-generated fixtures, using the exact
// production backfill before measuring the unchanged live workload.
func seedJointMetricHours(ctx context.Context, tx *sql.Tx) (int64, error) {
	migration, err := os.ReadFile("../store/migrations/053_metric_history_hours.sql")
	if err != nil {
		return 0, err
	}
	prefix := []byte("INSERT INTO metric_history_hours\n")
	if bytes.Count(migration, prefix) != 1 {
		return 0, errors.New("metric hour backfill marker differs")
	}
	_, body, _ := bytes.Cut(migration, prefix)
	statement, _, found := bytes.Cut(body, []byte(";"))
	if !found {
		return 0, errors.New("metric hour backfill incomplete")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM metric_history_hours"); err != nil {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, string(prefix)+string(statement)+";")
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM metric_history_hours_dirty"); err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func TestJointMetricHoursSeedUsesProductionBackfillAndRollback(t *testing.T) {
	ctx := context.Background()
	// Use a separately owned file so the test exercises the same SQL path as the
	// dense seed, without exposing a Store connection or changing production APIs.
	file := filepath.Join(t.TempDir(), "metric-seed.db")
	s2, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	node, _, err := s2.CreateNode(ctx, store.CreateNodeParams{Name: "metric seed"})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO metric_samples(node_id,captured_at,cpu_usage,memory_used,memory_total,disk_used,disk_total,net_rx_rate,net_tx_rate,net_rx_total,net_tx_total,report_json) VALUES(?,'2026-01-01T00:00:00Z',17,0,0,0,0,0,0,0,0,'{}')`, node.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_metric_seed BEFORE DELETE ON metric_history_hours_dirty BEGIN SELECT RAISE(ABORT,'synthetic seed failure'); END`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seedJointMetricHours(ctx, tx); err == nil {
		t.Fatal("seed failure hidden")
	}
	tx.Rollback()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM metric_history_hours`).Scan(&count); err != nil || count != 0 {
		t.Fatal("failed seed left a cache", count, err)
	}
	if _, err := db.Exec(`DROP TRIGGER reject_metric_seed`); err != nil {
		t.Fatal(err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := seedJointMetricHours(ctx, tx)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	points, err := s2.MetricHistoryRange(ctx, node.ID, base, base.Add(2*time.Hour), 3600)
	if err != nil || len(points) != 1 || points[0].CPUPercent != 17 {
		t.Fatal(points, err)
	}
}
