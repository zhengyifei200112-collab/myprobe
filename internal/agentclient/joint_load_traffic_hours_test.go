package agentclient

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/zhengyifei200112-collab/myprobe/internal/store"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// Include the derived read state in SQL-generated fixtures, using the exact
// production backfill before measuring the unchanged live workload.
func seedJointTrafficHours(ctx context.Context, tx *sql.Tx) (int64, error) {
	migration, err := os.ReadFile("../store/migrations/055_traffic_retained_hours.sql")
	if err != nil {
		return 0, err
	}
	prefix := []byte("INSERT INTO traffic_history_hours\n")
	if bytes.Count(migration, prefix) != 1 {
		return 0, errors.New("traffic hour backfill marker differs")
	}
	_, body, _ := bytes.Cut(migration, prefix)
	statement, _, found := bytes.Cut(body, []byte(";"))
	if !found {
		return 0, errors.New("traffic hour backfill incomplete")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM traffic_history_hours"); err != nil {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, string(prefix)+string(statement)+";")
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM traffic_history_hours_dirty"); err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func TestJointTrafficHoursSeedUsesProductionBackfillAndRollback(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "traffic-seed.db")
	s, err := store.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, _, err := s.CreateNode(ctx, store.CreateNodeParams{Name: "traffic seed"})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO traffic_rollups(node_id,bucket_seconds,bucket_at,rx_bytes,tx_bytes) VALUES(?,60,'2026-01-01T00:00:00Z',?,17)`, node.ID, int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_traffic_seed BEFORE DELETE ON traffic_history_hours_dirty BEGIN SELECT RAISE(ABORT,'synthetic seed failure'); END`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seedJointTrafficHours(ctx, tx); err == nil {
		t.Fatal("seed failure hidden")
	}
	tx.Rollback()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours`).Scan(&count); err != nil || count != 0 {
		t.Fatal("failed seed left a cache", count, err)
	}
	if _, err := db.Exec(`DROP TRIGGER reject_traffic_seed`); err != nil {
		t.Fatal(err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := seedJointTrafficHours(ctx, tx)
	if err != nil || rows != 1 {
		tx.Rollback()
		t.Fatal(rows, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var low, high int64
	if err := db.QueryRow(`SELECT rx_low,rx_high FROM traffic_history_hours WHERE node_id=?`, node.ID).Scan(&low, &high); err != nil || uint64(low)+(uint64(high)<<32) != uint64(math.MaxInt64) {
		t.Fatal("seed rounded the counter limbs", low, high, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM traffic_history_hours_dirty`).Scan(&count); err != nil || count != 0 {
		t.Fatal("seed left pending hours", count, err)
	}
}
