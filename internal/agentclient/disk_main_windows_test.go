//go:build windows

package agentclient

import (
	"os"
	"testing"

	"github.com/zhengyifei200112-collab/myprobe/internal/collector"
)

func TestMain(m *testing.M) {
	if code, ok := collector.DiskProbeRequest(os.Args, os.Stdout); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
