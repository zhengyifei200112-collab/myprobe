package agentgateway

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
	v2 "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v2"
)

func startTestIngress(t *testing.T, capacity int) (chan socketIngress, <-chan struct{}, context.Context, context.CancelFunc, func(protocol.Envelope) error) {
	t.Helper()
	session, peer := sessionWritePair(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	frames := make(chan socketIngress, capacity)
	done := make(chan struct{})
	go func() {
		defer close(done)
		readSocketIngress(ctx, session.connection, cancel, frames)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("connection-owned reader did not stop")
		}
	})
	return frames, done, ctx, cancel, func(frame protocol.Envelope) error { return wsjson.Write(ctx, peer, frame) }
}

func TestSocketIngressReceiptAndFIFO(t *testing.T) {
	frames, _, ctx, _, write := startTestIngress(t, socketIngressCapacity)
	before := time.Now()
	for i := uint64(1); i <= 3; i++ {
		frame, _ := protocol.NewEnvelope(protocol.TypeHeartbeat, i, nil)
		frame.SentAt = before.Add(-time.Hour) // Never use the peer's clock as receipt.
		if err := write(frame); err != nil {
			t.Fatal(err)
		}
	}
	var last time.Time
	for i := uint64(1); i <= 3; i++ {
		select {
		case got := <-frames:
			if got.envelope.Sequence != i || got.receivedAt.Before(before) || got.receivedAt.After(time.Now()) || got.receivedAt.Before(last) {
				t.Fatal("receipt or FIFO changed", got)
			}
			last = got.receivedAt
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestSocketIngressOverflowCancelsSession(t *testing.T) {
	frames, done, ctx, _, write := startTestIngress(t, socketIngressCapacity)
	for i := 0; i <= socketIngressCapacity; i++ {
		frame, _ := protocol.NewEnvelope(protocol.TypeHeartbeat, uint64(i+1), nil)
		if err := write(frame); err != nil && i != socketIngressCapacity {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overflow did not terminate the reader")
	}
	if ctx.Err() == nil || len(frames) != socketIngressCapacity {
		t.Fatal("unbounded buffering or uncanceled session", len(frames), ctx.Err())
	}
}

func TestSocketIngressCancellationStopsIdleReader(t *testing.T) {
	_, done, _, cancel, _ := startTestIngress(t, socketIngressCapacity)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle reader survived cancellation")
	}
}

func TestSocketIngressRetainsAgentPendingBurst(t *testing.T) {
	frames, _, ctx, _, write := startTestIngress(t, socketIngressCapacity)
	// The existing Agent can replay 32 immutable pending network results after
	// reconnect, together with a report. A bounded receiver must fit that burst
	// even when the first storage operation cannot make progress yet.
	for i := uint64(1); i <= 33; i++ {
		kind := v2.TypeNetworkResult
		if i == 1 {
			kind = protocol.TypeReport
		}
		frame, _ := protocol.NewEnvelope(kind, i, nil)
		if err := write(frame); err != nil {
			t.Fatalf("existing Agent burst disconnected at frame %d: %v", i, err)
		}
	}
	for i := uint64(1); i <= 33; i++ {
		select {
		case frame, ok := <-frames:
			if !ok || ctx.Err() != nil || frame.envelope.Sequence != i {
				t.Fatal("existing Agent burst exceeded admission capacity", i, frame.envelope.Sequence, ctx.Err())
			}
		case <-ctx.Done():
			t.Fatal("existing Agent burst canceled", ctx.Err())
		}
	}
}
