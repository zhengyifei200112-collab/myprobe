package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

type deadlineHTTPFixture struct {
	items []store.HTTPAssignment
	mu    sync.Mutex
	calls int
}

func (f *deadlineHTTPFixture) ListHTTPAssignments(context.Context) ([]store.HTTPAssignment, error) {
	return f.items, nil
}
func (f *deadlineHTTPFixture) DispatchHTTP(ctx context.Context, _, _ string, _ time.Time) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func TestHTTPDispatchDiagnosticsDistinguishQueueAndCallExpiry(t *testing.T) {
	// Four live workers exhaust the remaining window. The other four jobs
	// expire before entering the dispatcher; they must remain failed/missing.
	now := time.Now().UTC()
	slot := now.Add(-4500 * time.Millisecond)
	f := &deadlineHTTPFixture{}
	for i := 0; i < 8; i++ {
		f.items = append(f.items, store.HTTPAssignment{ServiceID: "private-service", NodeID: fmt.Sprintf("private-node-%d", i), Revision: 1, IntervalSeconds: 30, Anchor: slot})
	}
	var output bytes.Buffer
	s := NewHTTP(f, f, slog.New(slog.NewJSONHandler(&output, nil)))
	s.dispatch(context.Background(), now)
	c := s.Diagnostics().LastCycle
	if c.Due != 8 || c.Dispatched != 0 || c.Failed != 8 || c.ExpiredDuringDispatch != 4 || c.ExpiredBeforeDispatch != 4 || f.calls != 4 {
		t.Fatalf("wrong stages or missing accounting: %+v calls=%d", c, f.calls)
	}
	if c.MaxQueueWaitSeconds <= 0 || c.MaxDispatchSeconds <= 0 || c.AssignmentReadSeconds < 0 {
		t.Fatalf("missing measured times: %+v", c)
	}
	var record map[string]any
	raw := append([]byte(nil), output.Bytes()...)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&record); err != nil {
		t.Fatal(err)
	}
	if record["msg"] != "HTTP dispatch cycle incomplete" || record["expired_before_dispatch"] != float64(4) || record["expired_during_dispatch"] != float64(4) {
		t.Fatalf("incomplete evidence: %+v", record)
	}
	if err := decoder.Decode(&record); err != io.EOF {
		t.Fatal("expected one aggregate record per cycle")
	}
	if bytes.Contains(raw, []byte("private-service")) || bytes.Contains(raw, []byte("private-node")) {
		t.Fatal("aggregate record leaked identifiers")
	}
	// Later cycles may replace the health snapshot, but the private log record
	// must remain available. This does not retry the already attempted slots.
	s.dispatch(context.Background(), time.Now().UTC())
	if f.calls != 4 || s.Diagnostics().LastCycle.Due != 0 {
		t.Fatal("expired assignments were replayed")
	}
	if !bytes.Equal(output.Bytes(), raw) {
		t.Fatal("an idle cycle appended or removed diagnostic records")
	}
}

func TestHTTPDispatchDiagnosticsDoNotLogShutdownAsExpiry(t *testing.T) {
	now := time.Now().UTC()
	f := &deadlineHTTPFixture{items: []store.HTTPAssignment{{ServiceID: "service", NodeID: "node", Revision: 1, IntervalSeconds: 30, Anchor: now}}}
	var output bytes.Buffer
	s := NewHTTP(f, f, slog.New(slog.NewJSONHandler(&output, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.dispatch(ctx, now)
	c := s.Diagnostics().LastCycle
	if c.ExpiredBeforeDispatch != 0 || c.ExpiredDuringDispatch != 0 || output.Len() != 0 {
		t.Fatalf("shutdown cancellation was logged as expiry: %+v %s", c, output.String())
	}
}
