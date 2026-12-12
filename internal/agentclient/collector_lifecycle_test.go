package agentclient

import (
	"context"
	"errors"
	"testing"
)

type lifecycleMetrics struct {
	fakeMetrics
	started, closed int
	err             error
}

func (f *lifecycleMetrics) Start(context.Context) { f.started++ }
func (f *lifecycleMetrics) Close() error          { f.closed++; return f.err }

func TestCollectorLifecyclePropagatesUnconfirmedShutdown(t *testing.T) {
	want := errors.New("synthetic unconfirmed collector shutdown")
	source := &lifecycleMetrics{err: want}
	client := configClient(t, "http://127.0.0.1:1", source)
	// No live endpoint: a canceled lifetime must close the owned collector too.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.Run(ctx); !errors.Is(err, want) || source.started != 1 || source.closed != 1 {
		t.Fatal("collector lifecycle or shutdown failure was lost")
	}
}
