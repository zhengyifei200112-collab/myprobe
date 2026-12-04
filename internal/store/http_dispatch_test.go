package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhengyifei200112-collab/myprobe/internal/protocol/httpcheck"
	"modernc.org/sqlite"
)

func TestHTTPDispatchCanceledWhileWaitingForWriter(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, filepath.Join(httpFixtureDir(t), "http-dispatch-cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	node, _, err := database.CreateNode(ctx, CreateNodeParams{Name: "dispatch cancellation"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := database.SaveHTTPService(ctx, HTTPService{
		Name: "dispatch cancellation", Enabled: true, IntervalSeconds: 30, NodeIDs: []string{node.ID},
		Spec: httpcheck.Spec{URL: "http://example.test/", Method: "GET", StatusCodes: []int{200}, TimeoutMS: 100, MaxBodyBytes: 1024},
	})
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := database.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, "UPDATE http_services SET name=name WHERE id=?", service.ID); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := database.CreateHTTPDispatchTask(canceled, service.ID, node.ID, time.Now().UTC())
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled dispatch: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("canceled dispatch did not exit")
	}
	var tasks int
	if err := database.db.QueryRowContext(ctx, "SELECT count(*) FROM http_tasks").Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("canceled dispatch retained %d tasks: %v", tasks, err)
	}
}

type dispatchInterruptError struct{}

func (dispatchInterruptError) Error() string { return "synthetic SQLITE_INTERRUPT" }
func (dispatchInterruptError) Code() int     { return 9 }

type dispatchCancelFault struct {
	stage  string
	cancel context.CancelFunc
	fired  atomic.Bool
}

func (p *dispatchCancelFault) interrupt(stage string) error {
	if p.stage == stage && p.fired.CompareAndSwap(false, true) {
		p.cancel()
		return dispatchInterruptError{}
	}
	return nil
}

type dispatchFaultDriver struct{ fault *dispatchCancelFault }

func (d dispatchFaultDriver) Open(name string) (driver.Conn, error) {
	c, err := (&sqlite.Driver{}).Open(name)
	if err != nil {
		return nil, err
	}
	return &dispatchFaultConn{Conn: c, fault: d.fault}, nil
}

type dispatchFaultConn struct {
	driver.Conn
	fault *dispatchCancelFault
}

func (c *dispatchFaultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if !opts.ReadOnly {
		if err := c.fault.interrupt("begin"); err != nil {
			return nil, err
		}
	}
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}
func (c *dispatchFaultConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(q, "FROM http_services WHERE id=") {
		if err := c.fault.interrupt("read"); err != nil {
			return nil, err
		}
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}
func (c *dispatchFaultConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	stage := ""
	if strings.Contains(q, "UPDATE http_services SET revision=revision") {
		stage = "reserve"
	}
	if strings.Contains(q, "INSERT INTO http_tasks") {
		stage = "insert"
	}
	if stage != "" {
		if err := c.fault.interrupt(stage); err != nil {
			return nil, err
		}
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

// CI observed a real SQLite INTERRUPT instead of context.Canceled. The trace
// does not identify which dispatch SQL stage returned it; cover every pre-commit
// boundary without sleeps or depending on a scheduler race to reproduce it.
func TestHTTPDispatchMapsInterruptedCancellationAtEverySQLStage(t *testing.T) {
	for _, stage := range []string{"read", "begin", "reserve", "insert"} {
		t.Run(stage, func(t *testing.T) {
			ctx := context.Background()
			file := filepath.Join(httpFixtureDir(t), "dispatch-interrupt.db")
			s, err := Open(ctx, file)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			node, _, err := s.CreateNode(ctx, CreateNodeParams{Name: "dispatch interrupt"})
			if err != nil {
				t.Fatal(err)
			}
			service, err := s.SaveHTTPService(ctx, HTTPService{Name: "dispatch interrupt", Enabled: true, IntervalSeconds: 30, NodeIDs: []string{node.ID}, Spec: httpcheck.Spec{URL: "http://example.test/", Method: "GET", StatusCodes: []int{200}, TimeoutMS: 100, MaxBodyBytes: 1024}})
			if err != nil {
				t.Fatal(err)
			}
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			fault := &dispatchCancelFault{stage: stage, cancel: cancel}
			name := "myprobe-dispatch-interrupt-" + randomID()
			sql.Register(name, dispatchFaultDriver{fault: fault})
			db, err := sql.Open(name, sqliteDSN(file))
			if err != nil {
				t.Fatal(err)
			}
			if err = s.db.Close(); err != nil {
				t.Fatal(err)
			}
			s.db = db
			_, err = s.CreateHTTPDispatchTask(request, service.ID, node.ID, time.Now().UTC())
			if !fault.fired.Load() {
				t.Fatal("SQL stage not exercised")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stage=%s error=%v context=%v", stage, err, request.Err())
			}
			var tasks int
			if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM http_tasks").Scan(&tasks); err != nil || tasks != 0 {
				t.Fatalf("cancelled stage retained tasks=%d error=%v", tasks, err)
			}
		})
	}
}

func TestHTTPDispatchContextErrorPreservesOtherOutcomes(t *testing.T) {
	active := context.Background()
	interrupt := error(dispatchInterruptError{})
	if got := httpDispatchContextError(active, interrupt); got != interrupt {
		t.Fatalf("active interruption hidden: %v", got)
	}
	cancelled, cancel := context.WithCancel(active)
	cancel()
	constraint := error(reservationCode(19))
	if got := httpDispatchContextError(cancelled, constraint); got != constraint {
		t.Fatalf("constraint hidden: %v", got)
	}
	if got := httpDispatchContextError(cancelled, nil); got != nil {
		t.Fatalf("completed operation changed to cancellation: %v", got)
	}
	deadline, stop := context.WithDeadline(active, time.Now().Add(-time.Second))
	defer stop()
	if got := httpDispatchContextError(deadline, interrupt); !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("deadline not preserved: %v", got)
	}
}
