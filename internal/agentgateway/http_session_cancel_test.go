package agentgateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zhengyifei200112-collab/myprobe/internal/protocol/httpcheck"
	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

// A busy HTTP result writer must not keep an expired scheduler worker waiting
// for the session mutex. Neither path may reach the Store after cancellation.
func TestHTTPSessionWaitHonorsCancellation(t *testing.T) {
	for _, operation := range []string{"dispatch", "result"} {
		for _, cancelBeforeCall := range []bool{false, true} {
			name := operation + "/deadline"
			if cancelBeforeCall {
				name = operation + "/already-canceled"
			}
			t.Run(name, func(t *testing.T) {
				session := &agentSession{httpAllowed: true, httpPending: map[string]time.Time{"pending": time.Now().Add(time.Minute)}}
				database, err := store.Open(context.Background(), ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				defer database.Close()
				gateway := New(database, NewHub())
				gateway.EnableHTTPProbes(true)
				gateway.sessions["node"] = session
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				want := context.DeadlineExceeded
				if cancelBeforeCall {
					cancel()
					want = context.Canceled
				}
				session.httpMu.Lock()
				done := make(chan error, 1)
				go func() {
					if operation == "dispatch" {
						done <- gateway.DispatchHTTP(ctx, "node", "service", time.Now())
					} else {
						done <- gateway.saveHTTPResult(ctx, session, "node", httpcheck.Result{TaskID: "pending"})
					}
				}()
				select {
				case err := <-done:
					if !errors.Is(err, want) {
						t.Errorf("expected %v, got %v", want, err)
					}
				case <-time.After(time.Second):
					// Keep the intentionally blocked operation out of the Store when
					// reproducing the old behavior, then drain it before the test exits.
					gateway.EnableHTTPProbes(false)
					delete(session.httpPending, "pending")
					session.httpMu.Unlock()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Fatal("operation failed to drain after releasing its lock")
					}
					t.Fatal("canceled HTTP operation remained blocked behind session work")
				}
				if len(session.httpPending) != 1 {
					t.Error("canceled operation changed pending tasks")
				}
				session.httpMu.Unlock()
			})
		}
	}
}
