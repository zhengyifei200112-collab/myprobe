//go:build !windows

package collector

import (
	"context"
	"io"

	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
)

type platformDisks struct{}

func (c *Collector) initDisks()   {}
func (c *Collector) updateDisks() {}
func (c *Collector) collectDiskMetrics(ctx context.Context) ([]protocol.DiskMetric, *protocol.DiskCollection) {
	return c.collectDisksSync(ctx), nil
}

// Non-Windows agents retain the original collection and process behavior.
func DiskProbeRequest([]string, io.Writer) (int, bool) { return 0, false }
