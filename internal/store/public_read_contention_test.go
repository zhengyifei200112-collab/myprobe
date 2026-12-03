package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func publicReadFileFixture(t *testing.T) (*Store, Node, time.Time) {
	t.Helper()
	ctx := context.Background()
	database, err := Open(ctx, filepath.Join(httpFixtureDir(t), "public reads.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	node, _, err := database.CreateNode(ctx, CreateNodeParams{Name: "public reader"})
	if err != nil {
		t.Fatal(err)
	}
	return database, node, time.Now().UTC()
}

func TestPublicReadsAvoidWriterQueue(t *testing.T) {
	database, node, now := publicReadFileFixture(t)
	ctx := context.Background()
	wantNodes, err := database.ListPublicNodes(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	wantSettings, err := database.GetSiteSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fallbackTime := now.AddDate(0, 1, 0)
	wantTraffic, err := database.TrafficUsage(ctx, node.ID, nil, fallbackTime)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name string
		read func(context.Context) error
	}{
		{"overview", func(ctx context.Context) error {
			got, err := database.ListPublicNodes(ctx, now)
			if err == nil && !reflect.DeepEqual(got, wantNodes) {
				return errors.New("public snapshot changed while writer was reserved")
			}
			return err
		}},
		{"settings", func(ctx context.Context) error {
			got, err := database.GetSiteSettings(ctx)
			if err == nil && !reflect.DeepEqual(got, wantSettings) {
				return errors.New("site settings changed while writer was reserved")
			}
			return err
		}},
		{"history-visibility", func(ctx context.Context) error {
			visible, err := database.NodeIsPublic(ctx, node.ID)
			if err == nil && !visible {
				return errors.New("committed public node disappeared")
			}
			return err
		}},
		{"detail", func(ctx context.Context) error {
			got, err := database.PublicNode(ctx, node.ID, now)
			if err == nil && (len(wantNodes) != 1 || !reflect.DeepEqual(got, wantNodes[0])) {
				return errors.New("detail differs from the committed public snapshot")
			}
			return err
		}},
		{"traffic-fallback", func(ctx context.Context) error {
			got, err := database.TrafficUsage(ctx, node.ID, nil, fallbackTime)
			if err == nil && !reflect.DeepEqual(got, wantTraffic) {
				return errors.New("billing fallback changed while writer was reserved")
			}
			return err
		}},
	} {
		t.Run(check.name, func(t *testing.T) {
			tx, err := database.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, "UPDATE nodes SET name=name WHERE id=?", node.ID); err != nil {
				t.Fatal(err)
			}
			writers, stopWriters := context.WithTimeout(ctx, 10*time.Second)
			defer stopWriters()
			capacity := database.db.Stats().MaxOpenConnections
			if capacity != 4 {
				t.Fatalf("unexpected primary pool configuration: %d", capacity)
			}
			pending := make(chan error, capacity-1)
			for range capacity - 1 {
				go func() {
					_, err := database.db.ExecContext(writers, "UPDATE nodes SET name=name WHERE id=?", node.ID)
					pending <- err
				}()
			}
			defer func() {
				tx.Rollback()
				for range capacity - 1 {
					if err := <-pending; err != nil {
						t.Errorf("pending writer failed after releasing reservation: %v", err)
					}
				}
			}()
			for database.db.Stats().InUse != capacity && writers.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			if writers.Err() != nil {
				t.Fatal("concurrent writes did not fill the primary pool")
			}
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			// Real concurrent writes occupy the unchanged four-connection pool.
			// They cannot finish until this test releases its reserved writer.
			if err := check.read(readCtx); err != nil {
				t.Fatalf("public read queued behind the reserved writer: %v", err)
			}
			if stats := database.publicDB.Stats(); stats.InUse != 0 || stats.Idle > 1 {
				t.Fatalf("read retained a connection or snapshot: %+v", stats)
			}
		})
	}
}

func TestPublicReadVisibilityFollowsCommit(t *testing.T) {
	database, node, now := publicReadFileFixture(t)
	ctx := context.Background()
	tx, err := database.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE nodes SET hidden=1 WHERE id=?", node.ID); err != nil {
		t.Fatal(err)
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	visible, err := database.NodeIsPublic(readCtx, node.ID)
	if err != nil || !visible {
		t.Fatalf("uncommitted visibility change affected a reader: visible=%v err=%v", visible, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	visible, err = database.NodeIsPublic(ctx, node.ID)
	if err != nil || visible {
		t.Fatalf("committed hidden node remained public: visible=%v err=%v", visible, err)
	}
	if _, err := database.PublicNode(ctx, node.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden detail did not return not found: %v", err)
	}
	nodes, err := database.ListPublicNodes(ctx, now)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("hidden node remained in public overview: count=%d err=%v", len(nodes), err)
	}
}

func TestPublicReadsAvoidHistoryQueue(t *testing.T) {
	database, node, now := publicReadFileFixture(t)
	ctx := context.Background()
	// Keep the real history pool capacity unchanged. Both slots can be busy
	// with long historical queries while metadata is needed for a dashboard.
	for range database.historyDB.Stats().MaxOpenConnections {
		conn, err := database.historyDB.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := database.ListPublicNodes(readCtx, now); err != nil {
		t.Fatalf("public read queued behind busy history readers: %v", err)
	}
	if visible, err := database.NodeIsPublic(readCtx, node.ID); err != nil || !visible {
		t.Fatalf("visibility queued behind busy history readers: visible=%v err=%v", visible, err)
	}
}

func TestPublicReadPoolReadonlyAndClosed(t *testing.T) {
	database, node, _ := publicReadFileFixture(t)
	ctx := context.Background()
	if database.publicDB == nil || database.publicDB == database.db || database.publicDB == database.historyDB {
		t.Fatal("file dashboard reads must own their bounded pool")
	}
	if stats := database.publicDB.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("unbounded dashboard reader pool: %+v", stats)
	}
	if _, err := database.publicDB.ExecContext(ctx, "UPDATE nodes SET hidden=1 WHERE id=?", node.ID); err == nil {
		t.Fatal("dashboard connection accepted a write")
	}
	var mapped int64
	if err := database.publicDB.QueryRowContext(ctx, "PRAGMA mmap_size").Scan(&mapped); err != nil || mapped != 0 {
		t.Fatalf("metadata reader mapped the history database: bytes=%d err=%v", mapped, err)
	}
	if _, err := database.db.ExecContext(ctx, "UPDATE nodes SET name=name WHERE id=?", node.ID); err != nil {
		t.Fatal("read-only pool affected the writer", err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if err := database.publicDB.PingContext(ctx); err == nil {
		t.Fatal("dashboard pool remained usable after Store.Close")
	}
}
