//go:build windows

package collector

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--collector-test-hang" {
		fmt.Fprintln(os.Stdout, "ready")
		for {
			time.Sleep(time.Hour)
		}
	}
	if code, ok := DiskProbeRequest(os.Args, os.Stdout); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
