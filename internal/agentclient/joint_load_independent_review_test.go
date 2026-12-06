//go:build linux

package agentclient

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This helper uses a synthetic exit command and a private fake systemctl, never
// a Server, real service or network endpoint. Its process exit is the assertion.
func TestJointIndependentReviewHelper(t *testing.T) {
	mode := os.Getenv("MYPROBE_REVIEW_REGRESSION_CHILD")
	if mode == "" {
		t.Skip("subprocess only")
	}
	root := jointFixtureRoot(t)
	for _, name := range []string{"joint.db", "joint.db-wal", "joint.db-shm"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("synthetic-"+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code := "0"
	if mode == "wrapper-failure" {
		code = "1"
	}
	cmd := exec.Command("/bin/sh", "-c", "exit "+code)
	if mode == "stop-deadline" {
		cmd = exec.Command("/bin/sleep", "60")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	s := &jointServer{cmd: cmd, done: done, stopCommand: func() {}, unit: "myprobe-joint-load-syntheticreview", pid: cmd.Process.Pid}
	ok := s.stop(t)
	if err := os.WriteFile(filepath.Join(root, "stop-returned.txt"), []byte(strconv.FormatBool(ok)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestJointIndependentReviewRetentionAndFailurePropagation(t *testing.T) {
	base := os.Getenv("MYPROBE_REVIEW_REGRESSION_OUTPUT")
	if base == "" {
		base = t.TempDir()
	}
	for _, mode := range []string{"normal", "wrapper-failure", "stop-deadline"} {
		t.Run(mode, func(t *testing.T) {
			parent := filepath.Join(base, mode)
			if err := os.Mkdir(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(parent, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			// Only the owned child's PATH contains this shim. No host systemctl runs.
			shim := "#!/bin/sh\nif [ \"$1\" = show ]; then printf 'LoadState=not-found\\nActiveState=inactive\\nMainPID=0\\n'; fi\n"
			if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(shim), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 26*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestJointIndependentReviewHelper$", "-test.v")
			cmd.Env = append(os.Environ(), "MYPROBE_REVIEW_REGRESSION_CHILD="+mode, "MYPROBE_TEST_LOAD_PRIVATE_FIXTURE_DIR="+parent, "PATH="+bin+":"+os.Getenv("PATH"))
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if err := os.WriteFile(filepath.Join(parent, "child.log"), out, 0o600); err != nil {
				t.Fatal(err)
			}
			if ctx.Err() != nil {
				t.Fatal("bounded helper did not terminate")
			}
			wantCode := 0
			if mode != "normal" {
				wantCode = 1
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantCode {
				t.Errorf("wrapper failure propagation: exit=%v, want %d; %s", err, wantCode, out)
			}
			entries, err := filepath.Glob(filepath.Join(parent, "joint-fixture-*"))
			if err != nil || len(entries) != 1 {
				t.Fatalf("fixture retired before external review: %d remain", len(entries))
			}
			root := entries[0]
			for _, name := range []string{"joint.db", "joint.db-wal", "joint.db-shm"} {
				data, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || string(data) != "synthetic-"+name {
					t.Fatalf("retained side file changed: %s", name)
				}
			}
			returned, err := os.ReadFile(filepath.Join(root, "stop-returned.txt"))
			if err != nil || string(returned) != strconv.FormatBool(mode == "normal") {
				t.Fatal("stop did not report wrapper status")
			}
			if mode == "wrapper-failure" && !strings.Contains(string(out), "owned Server command did not complete successfully") {
				t.Fatal("child failed for an unrelated reason")
			}
			if mode == "stop-deadline" && !strings.Contains(string(out), "owned Server command exceeded the stop deadline") {
				t.Fatal("deadline child failed for an unrelated reason")
			}
			// An independent failure is recorded after the Go child has exited.
			// It cannot retroactively mark that child failed, or delete its files.
			if err := os.WriteFile(filepath.Join(parent, "independent-review.json"), []byte(`{"accepted":false}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "joint.db-wal")); err != nil {
				t.Fatal("external failure lost retained WAL")
			}
			t.Log(fmt.Sprintf("synthetic child %s exit=%d, DB/WAL/SHM retained before and after independent rejection", mode, wantCode))
		})
	}
}
