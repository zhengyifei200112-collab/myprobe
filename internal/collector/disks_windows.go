//go:build windows

package collector

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
)

const diskCacheTTL = time.Minute
const diskRefreshPeriod = 15 * time.Second
const diskScanLimit = 20 * time.Second

var errDiskProbeUnreaped = errors.New("disk probe process did not exit")

type platformDisks struct{ sampler *diskSampler }
type diskScan func(context.Context, Config, func([]protocol.DiskMetric, bool)) error

type diskSampler struct {
	mu                             sync.Mutex
	config                         Config
	generation                     uint64
	scannedGeneration              uint64
	started, closed, busy          bool
	wake                           chan struct{}
	done                           chan struct{}
	cancel, cancelScan             context.CancelFunc
	lastAttempt, observed, expires time.Time
	metrics                        []protocol.DiskMetric
	incomplete                     bool
	fatal                          error
	scan                           diskScan
	now                            func() time.Time
}

func newDiskSampler(config Config, scan diskScan) *diskSampler {
	return &diskSampler{config: config, scan: scan, now: time.Now, wake: make(chan struct{}, 1), done: make(chan struct{})}
}
func (c *Collector) initDisks()                { c.disks.sampler = newDiskSampler(c.config, scanWindowsDisks) }
func (c *Collector) updateDisks()              { c.disks.sampler.update(c.config) }
func (c *Collector) Start(ctx context.Context) { c.disks.sampler.start(ctx) }
func (c *Collector) Close() error              { return c.disks.sampler.close() }
func (c *Collector) collectDiskMetrics(context.Context) ([]protocol.DiskMetric, *protocol.DiskCollection) {
	return c.disks.sampler.read()
}

func (s *diskSampler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *diskSampler) start(parent context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.started, s.cancel = true, cancel
	go s.run(ctx)
	s.signal()
}
func (s *diskSampler) update(config Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(config.Mounts, s.config.Mounts) && config.HostRoot == s.config.HostRoot {
		return
	}
	s.config = config
	s.generation++
	s.metrics = nil
	s.lastAttempt = time.Time{}
	if s.cancelScan != nil {
		s.cancelScan()
	}
	s.signal()
}
func (s *diskSampler) read() ([]protocol.DiskMetric, *protocol.DiskCollection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.started && !s.closed && s.fatal == nil && !s.busy && (s.lastAttempt.IsZero() || now.Sub(s.lastAttempt) >= diskRefreshPeriod) {
		s.signal()
	}
	if !s.closed && len(s.metrics) > 0 && now.Before(s.expires) {
		observed, expires := s.observed.UTC(), s.expires.UTC()
		return slices.Clone(s.metrics), &protocol.DiskCollection{State: "cached", ObservedAt: &observed, ExpiresAt: &expires, Incomplete: s.incomplete}
	}
	state := "unavailable"
	if s.started && !s.closed && s.fatal == nil && (s.busy || s.lastAttempt.IsZero()) {
		state = "pending"
	}
	return nil, &protocol.DiskCollection{State: state}
}
func (s *diskSampler) run(ctx context.Context) {
	defer close(s.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if s.closed || s.fatal != nil {
			s.mu.Unlock()
			return
		}
		config, generation := s.config, s.generation
		started := s.now()
		if !s.lastAttempt.IsZero() && s.scannedGeneration == generation && started.Sub(s.lastAttempt) < diskRefreshPeriod {
			s.mu.Unlock()
			continue
		}
		s.scannedGeneration = generation
		s.lastAttempt, s.busy = started, true
		scanCtx, cancel := context.WithTimeout(ctx, diskScanLimit)
		s.cancelScan = cancel
		s.mu.Unlock()
		err := s.scan(scanCtx, config, func(metrics []protocol.DiskMetric, incomplete bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.closed || scanCtx.Err() != nil || generation != s.generation || len(metrics) == 0 {
				return
			}
			s.metrics, s.observed, s.expires, s.incomplete = slices.Clone(metrics), started, started.Add(diskCacheTTL), incomplete
		})
		cancel()
		s.mu.Lock()
		s.busy = false
		s.cancelScan = nil
		if errors.Is(err, errDiskProbeUnreaped) {
			s.fatal = err
		}
		fatal := s.fatal != nil
		s.mu.Unlock()
		if fatal {
			return
		} // never stack another process after an unconfirmed exit
	}
}
func (s *diskSampler) close() error {
	s.mu.Lock()
	s.closed = true
	started, cancel := s.started, s.cancel
	s.mu.Unlock()
	if !started {
		return nil
	}
	cancel()
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.fatal
	case <-time.After(2 * time.Second):
		return errors.New("disk sampler shutdown deadline exceeded")
	}
}
