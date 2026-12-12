package agentclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Directly exercises the existing Write/close/receipt/CLI seams; only the
// POSIX admission check is bypassed for these Windows-hosted synthetic units.
func compressedFixture(t *testing.T, name string, compressed bool, dir string) *jointProcessLog {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	p := &jointProcessLog{file: f, limit: jointRuntimeGCLogLimit, traceGC: true, serverPID: 12345, serverUnit: "synthetic-only"}
	if compressed {
		p.compressed = newJointCompressedLog(p)
	}
	t.Cleanup(func() { _ = f.Close() })
	return p
}

func gcLine(n int) string {
	return fmt.Sprintf("gc %d @%d.000s 1%%: 0.1+0.2+0.1 ms clock, 0.2+0/0.1/0.2+0.2 ms cpu, 10->8->3 MB, 20 MB goal, 0 MB stacks, 0 MB globals, 2 P\n", n, n)
}

func reviewLogCLI(t *testing.T, p *jointProcessLog, pass bool) map[string]any {
	t.Helper()
	node := os.Getenv("MYPROBE_GC_NODE")
	if node == "" {
		var err error
		node, err = exec.LookPath("node")
		if err != nil {
			t.Fatal("Node required for the affected actual reader CLI")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("../..", "scripts", "review-joint-gc-trace.cjs"), p.file.Name())
	var out, errout bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	err := cmd.Run()
	if pass {
		if err != nil {
			t.Fatalf("reader: %v %s", err, errout.String())
		}
		var v map[string]any
		if json.Unmarshal(out.Bytes(), &v) != nil {
			t.Fatal("reader output invalid")
		}
		return v
	}
	if err == nil || out.Len() != 0 {
		t.Fatal("rejection returned success or a partial projection")
	}
	return nil
}

func closeoutFixture(t *testing.T, p *jointProcessLog) jointProcessCloseout {
	t.Helper()
	b, err := os.ReadFile(p.file.Name() + ".closeout.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 8192 {
		t.Fatal("closeout exceeded existing metadata budget")
	}
	var v jointProcessCloseout
	if json.Unmarshal(b, &v) != nil {
		t.Fatal("closeout invalid")
	}
	return v
}

func TestJointCompressedLogEncoding(t *testing.T) {
	for _, v := range []struct {
		value     string
		trace, ok bool
	}{{"", false, true}, {"", true, true}, {"gzip", true, true}, {"gzip", false, false}, {"raw", true, false}, {"gzip-latest", true, false}} {
		enabled, err := jointProcessLogEncoding(v.value, v.trace)
		if (err == nil) != v.ok || enabled != (v.value == "gzip" && v.trace) {
			t.Fatal("ambiguous encoding or fallback")
		}
	}
}

func TestJointCompressedLogPinnedServer(t *testing.T) {
	file := filepath.Join(t.TempDir(), "synthetic-not-executable")
	data := []byte("new synthetic pin fixture, never executed")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	expected := hex.EncodeToString(sum[:])
	if got, err := jointPinnedServer(file, expected); err != nil || got != file {
		t.Fatal("valid bytes rejected")
	}
	for _, v := range [][2]string{{"", expected}, {file, ""}, {file, strings.Repeat("0", 64)}, {file, strings.ToUpper(expected)}, {filepath.Dir(file), expected}, {"relative", expected}, {file + "-missing", expected}} {
		if _, err := jointPinnedServer(v[0], v[1]); err == nil {
			t.Fatal("missing or mismatched injection admitted")
		}
	}
	if err := os.WriteFile(file, []byte("changed synthetic bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := jointPinnedServer(file, expected); err == nil {
		t.Fatal("changed file admitted")
	}
}

func TestJointCompressedLogReplayRetainedSynthetic(t *testing.T) {
	source, dir := os.Getenv("MYPROBE_GC_SYNTHETIC_SOURCE"), os.Getenv("MYPROBE_GC_REPLAY_OUTPUT")
	if source == "" || dir == "" {
		t.Skip("explicit retained synthetic source and new private evidence root required")
	}
	f, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := compressedFixture(t, "old-cap-red", false, dir)
	next := compressedFixture(t, "gzip-green", true, dir)
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(h, old, next), f, make([]byte, 65536))
	if err != nil {
		t.Fatal(err)
	}
	if n <= jointRuntimeGCLogLimit+3728511 || hex.EncodeToString(h.Sum(nil)) != "bcf293cd326a28612b88f6460ab4e473f8f01ba4ded29f5591cfd8a1eb7c7dcc" {
		t.Fatal("retained synthetic source identity or coverage changed")
	}
	if old.close() != nil {
		t.Fatal("legacy writer changed")
	}
	red := closeoutFixture(t, old)
	if red.LogBytes != jointRuntimeGCLogLimit || red.DiscardedBytes != n-jointRuntimeGCLogLimit {
		t.Fatal("legacy cap not reproduced")
	}
	reviewLogCLI(t, old, false)
	if err := next.close(); err != nil {
		t.Fatal(err)
	}
	green := closeoutFixture(t, next)
	if green.Archive == nil || !green.Archive.Complete || green.DiscardedBytes != 0 || green.LogBytes > jointRuntimeGCLogLimit || int64(len(green.Archive.Segments)) != (n+jointGCSegmentLimit-1)/jointGCSegmentLimit {
		t.Fatal("archive not complete within original budget")
	}
	v := reviewLogCLI(t, next, true)
	if v["log_sha256"] != hex.EncodeToString(h.Sum(nil)) || v["log_bytes"] != float64(n) || v["cycles"] != float64(576) || v["forced_cycles"] != float64(0) {
		t.Fatal("full tail or natural GC sequence missing")
	}
	terminal := map[string]any{"synthetic_only": true, "source_sha256": hex.EncodeToString(h.Sum(nil)), "raw_bytes": n, "old_captured": red.LogBytes, "old_discarded": red.DiscardedBytes, "old_reader_rejected": true, "new_stored": green.LogBytes, "segments": len(green.Archive.Segments), "review": v, "capacity_accepted": false, "steady_memory_accepted": false}
	b, _ := json.MarshalIndent(terminal, "", "  ")
	out, err := os.OpenFile(filepath.Join(dir, "replay-terminal.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, we := out.Write(b)
	se := out.Sync()
	ce := out.Close()
	if we != nil || se != nil || ce != nil {
		t.Fatal("terminal failed")
	}
}

func TestJointCompressedLogBoundaryAndComparableReader(t *testing.T) {
	t.Run("v1-v2-observations", func(t *testing.T) {
		raw, gz := compressedFixture(t, "raw", false, ""), compressedFixture(t, "gzip", true, "")
		b := []byte("ordinary private output\n" + gcLine(1) + gcLine(2))
		raw.Write(b)
		gz.Write(b)
		if raw.close() != nil || gz.close() != nil {
			t.Fatal("close failed")
		}
		a, z := reviewLogCLI(t, raw, true), reviewLogCLI(t, gz, true)
		for _, k := range []string{"log_sha256", "log_bytes", "server_pid", "cycles", "first_runtime_seconds", "last_runtime_seconds", "observed_span_seconds", "forced_cycles", "live_heap_MiB"} {
			x, _ := json.Marshal(a[k])
			y, _ := json.Marshal(z[k])
			if !bytes.Equal(x, y) {
				t.Fatalf("observation mismatch %s", k)
			}
		}
	})
	t.Run("line-crosses-member", func(t *testing.T) {
		p := compressedFixture(t, "cross", true, "")
		block := bytes.Repeat([]byte("x\n"), 32768)
		for i := 0; i < 63; i++ {
			p.Write(block)
		}
		p.Write(bytes.Repeat([]byte("x\n"), 32765))
		p.Write([]byte(gcLine(1) + gcLine(2)))
		if p.close() != nil || len(closeoutFixture(t, p).Archive.Segments) != 2 {
			t.Fatal("member boundary not exercised")
		}
		v := reviewLogCLI(t, p, true)
		if v["cycles"] != float64(2) {
			t.Fatal("GC line split lost")
		}
	})
}

func TestJointCompressedLogRejectsFaults(t *testing.T) {
	for _, mode := range []string{"stored-cap", "decoded-cap", "counter-overflow", "write-error", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			p := compressedFixture(t, mode, true, "")
			block := make([]byte, 65536)
			switch mode {
			case "stored-cap":
				for i := 0; i < 513; i++ {
					if _, err := rand.Read(block); err != nil {
						t.Fatal(err)
					}
					p.Write(block)
				}
			case "decoded-cap":
				for i := 0; i < 1025; i++ {
					p.Write(block)
				}
			case "counter-overflow":
				p.compressed.read = math.MaxInt64
				p.Write([]byte("xx"))
			case "write-error":
				p.file.Close()
				p.Write([]byte(gcLine(1)))
			case "interrupted":
				p.Write([]byte(gcLine(1)))
				p.file.Sync()
				reviewLogCLI(t, p, false)
				return
			}
			if err := p.close(); err == nil {
				t.Fatal("fault not propagated from original close seam")
			}
			if p.written > jointRuntimeGCLogLimit || p.compressed.failure == nil {
				t.Fatal("budget overflow or missing sticky error")
			}
			closeoutFixture(t, p)
			reviewLogCLI(t, p, false)
			if p.close() == nil {
				t.Fatal("second close hid original failure")
			}
		})
	}
}

func TestJointCompressedLogRejectsTamperingAndBadGC(t *testing.T) {
	for _, mode := range []string{"offset", "raw-digest", "CRC", "missing-tail", "unfinished-line", "cycle-gap", "bad-number", "long-line"} {
		t.Run(mode, func(t *testing.T) {
			p := compressedFixture(t, mode, true, "")
			s := gcLine(1) + gcLine(2)
			switch mode {
			case "unfinished-line":
				s = strings.TrimSuffix(s, "\n")
			case "cycle-gap":
				s = gcLine(1) + gcLine(3)
			case "bad-number":
				s = strings.Replace(s, "gc 1", "gc 9007199254740993", 1)
			case "long-line":
				s = strings.Repeat("x", 128*1024+1) + "\n" + s
			}
			p.Write([]byte(s))
			if p.close() != nil {
				t.Fatal("fixture close failed")
			}
			if mode == "offset" || mode == "raw-digest" {
				v := closeoutFixture(t, p)
				if mode == "offset" {
					v.Archive.Segments[0].RawOffset++
				} else {
					v.Archive.RawSHA256 = strings.Repeat("0", 64)
				}
				b, _ := json.Marshal(v)
				if os.WriteFile(p.file.Name()+".closeout.json", b, 0o600) != nil {
					t.Fatal("tamper failed")
				}
			}
			if mode == "CRC" || mode == "missing-tail" {
				b, err := os.ReadFile(p.file.Name())
				if err != nil {
					t.Fatal(err)
				}
				if mode == "CRC" {
					b[len(b)-8] ^= 1
				} else {
					b = b[:len(b)-8]
				}
				if os.WriteFile(p.file.Name(), b, 0o600) != nil {
					t.Fatal("tamper failed")
				}
			}
			reviewLogCLI(t, p, false)
		})
	}
}
