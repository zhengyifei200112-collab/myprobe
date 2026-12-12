//go:build windows

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
)

func diskFixture() []protocol.DiskMetric {
	return []protocol.DiskMetric{{Mount: "X:", TotalBytes: 4096, UsedBytes: 1024, UsagePercent: 25}}
}
func waitDisk(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(time.Second)
	for time.Now().Before(end) {
		if check() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("disk fixture did not reach expected state")
}

func TestWindowsDiskCacheNormalAndFiniteExpiry(t *testing.T) {
	done := make(chan struct{})
	var once sync.Once
	s := newDiskSampler(Config{}, func(_ context.Context, _ Config, publish func([]protocol.DiskMetric, bool)) error {
		publish(diskFixture(), false)
		once.Do(func() { close(done) })
		return nil
	})
	s.start(context.Background())
	defer s.close()
	<-done
	metrics, status := s.read()
	if len(metrics) != 1 || metrics[0].UsedBytes != 1024 || status.State != "cached" || status.Incomplete || status.ExpiresAt.Sub(*status.ObservedAt) != diskCacheTTL {
		t.Fatal("actual nonzero disk statistics or finite cache lost")
	}
	metrics[0].UsedBytes = 0
	again, _ := s.read()
	if again[0].UsedBytes != 1024 {
		t.Fatal("cache leaked mutable slice")
	}
	s.mu.Lock()
	expiredAt := s.expires
	s.now = func() time.Time { return expiredAt }
	s.mu.Unlock()
	metrics, status = s.read()
	if len(metrics) != 0 || status.State == "cached" || status.ObservedAt != nil {
		t.Fatal("expired observations emitted as current values")
	}
}

func TestWindowsDiskPendingLateAndNoStacking(t *testing.T) {
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s := newDiskSampler(Config{}, func(ctx context.Context, _ Config, publish func([]protocol.DiskMetric, bool)) error {
		calls.Add(1)
		close(entered)
		select {
		case <-release:
			publish(diskFixture(), false)
		case <-ctx.Done():
		}
		close(finished)
		return ctx.Err()
	})
	s.start(context.Background())
	<-entered
	for range 200 {
		m, state := s.read()
		if len(m) != 0 || state.State != "pending" {
			t.Fatal("pending probe invented a zero-valued metric")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("slow probe stacked scans")
	}
	close(release)
	<-finished
	waitDisk(t, func() bool { _, state := s.read(); return state.State == "cached" })
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("queued reads caused another immediate scan")
	}
}

func TestWindowsDiskFailureDoesNotRenewCache(t *testing.T) {
	var calls atomic.Int32
	s := newDiskSampler(Config{}, func(_ context.Context, _ Config, publish func([]protocol.DiskMetric, bool)) error {
		if calls.Add(1) == 1 {
			publish(diskFixture(), false)
			return nil
		}
		return errors.New("synthetic unavailable")
	})
	s.start(context.Background())
	defer s.close()
	waitDisk(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.busy && !s.lastAttempt.IsZero() })
	_, before := s.read()
	s.mu.Lock()
	s.lastAttempt = time.Time{}
	s.mu.Unlock()
	s.signal()
	waitDisk(t, func() bool { return calls.Load() == 2 })
	_, after := s.read()
	if !before.ObservedAt.Equal(*after.ObservedAt) || !before.ExpiresAt.Equal(*after.ExpiresAt) {
		t.Fatal("failure renewed old values")
	}
}

func TestWindowsDiskCancellationRejectsLateResult(t *testing.T) {
	entered := make(chan struct{})
	s := newDiskSampler(Config{}, func(ctx context.Context, _ Config, publish func([]protocol.DiskMetric, bool)) error {
		close(entered)
		<-ctx.Done()
		publish(diskFixture(), false)
		return ctx.Err()
	})
	s.start(context.Background())
	<-entered
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	m, state := s.read()
	if len(m) != 0 || state.State != "unavailable" {
		t.Fatal("cancelled late output accepted")
	}
}

func TestWindowsDiskConfigGenerationRejectsOldSelection(t *testing.T) {
	entered := make(chan struct{})
	var calls atomic.Int32
	s := newDiskSampler(Config{}, func(ctx context.Context, cfg Config, publish func([]protocol.DiskMetric, bool)) error {
		if calls.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			publish(diskFixture(), false)
			return ctx.Err()
		}
		m := diskFixture()
		m[0].Mount = cfg.Mounts[0]
		publish(m, false)
		return nil
	})
	s.start(context.Background())
	defer s.close()
	<-entered
	s.update(Config{Mounts: []string{"Y:"}})
	waitDisk(t, func() bool { m, _ := s.read(); return len(m) == 1 && m[0].Mount == "Y:" })
	if calls.Load() != 2 {
		t.Fatal("configuration change stacked or lost a scan")
	}
}

func TestWindowsDiskUnreapedProcessStopsFurtherScans(t *testing.T) {
	var calls atomic.Int32
	s := newDiskSampler(Config{}, func(context.Context, Config, func([]protocol.DiskMetric, bool)) error {
		calls.Add(1)
		return errDiskProbeUnreaped
	})
	s.start(context.Background())
	<-s.done
	for range 100 {
		s.read()
	}
	if calls.Load() != 1 || !errors.Is(s.close(), errDiskProbeUnreaped) {
		t.Fatal("unknown process exit allowed further children or clean shutdown")
	}
}

func TestWindowsDiskScanKeepsHealthyDriveAfterOneFailure(t *testing.T) {
	var latest []protocol.DiskMetric
	partial := false
	probe := func(_ context.Context, args []string) ([]byte, error) {
		if args[1] == "list" {
			return json.Marshal(diskProbeReply{Roots: []string{`X:\`, `Y:\`}})
		}
		if args[2] == `X:\` {
			return nil, context.DeadlineExceeded
		}
		m := diskFixture()[0]
		m.Mount = args[2]
		return json.Marshal(diskProbeReply{Metric: &m})
	}
	err := scanDiskProbes(context.Background(), Config{}, func(m []protocol.DiskMetric, p bool) { latest = append([]protocol.DiskMetric(nil), m...); partial = p }, probe)
	if err != nil || len(latest) != 1 || latest[0].Mount != `Y:\` || !partial {
		t.Fatal("one failed drive hid healthy statistics")
	}
}

func TestWindowsDiskProbeReplyRejectsMalformedOrOversized(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`{"unexpected":1}`), []byte(`{} {}`), bytes.Repeat([]byte("x"), diskProbeOutputLimit+1)} {
		if decodeDiskReply(raw, new(diskProbeReply)) == nil {
			t.Fatal("unbounded or unknown reply accepted")
		}
	}
}

func TestWindowsDiskDiscoveryRejectsNoncanonicalOrRepeatedRoots(t *testing.T) {
	for _, roots := range [][]string{{`X:\`, `X:\`}, {`\\synthetic.invalid\share`}, {`X:`}, {`x:\`}} {
		calls := 0
		err := scanDiskProbes(context.Background(), Config{}, func([]protocol.DiskMetric, bool) {
			t.Fatal("invalid discovery published values")
		}, func(context.Context, []string) ([]byte, error) {
			calls++
			return json.Marshal(diskProbeReply{Roots: roots})
		})
		if err == nil || calls != 1 {
			t.Fatal("invalid discovery reached a usage probe")
		}
	}
}

func TestWindowsDiskProbeRealChildDeadlineAndReap(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	raw, err := runDiskProcess(ctx, exe, []string{"--collector-test-hang"})
	if !errors.Is(err, context.DeadlineExceeded) || !bytes.Contains(raw, []byte("ready")) || time.Since(start) > 2*time.Second {
		t.Fatalf("child was not actually started and bounded/reaped: %v", err)
	}
}

func TestWindowsDiskProbeRejectsUNCBeforeNativeAccess(t *testing.T) {
	for _, mount := range []string{`\\synthetic.invalid\share`, "https://synthetic.invalid", `relative`, "X:\\bad\x00"} {
		var out bytes.Buffer
		code, handled := DiskProbeRequest([]string{"own", diskProbeVerb, "usage", mount}, &out)
		if !handled || code == 0 || out.Len() != 0 {
			t.Fatal("nonlocal path allowed disk access")
		}
	}
}
