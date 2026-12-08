//go:build windows

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/shirou/gopsutil/v4/disk"
	protocol "github.com/zhengyifei200112-collab/myprobe/internal/protocol/v1"
	"golang.org/x/sys/windows"
)

const diskProbeVerb = "--myprobe-internal-disk-v1"
const diskProbeLimit = time.Second
const diskProbeExitLimit = 750 * time.Millisecond
const diskProbeOutputLimit = 4096

type diskProbeReply struct {
	Roots      []string             `json:"roots,omitempty"`
	Metric     *protocol.DiskMetric `json:"metric,omitempty"`
	Incomplete bool                 `json:"incomplete,omitempty"`
}

// DiskProbeRequest is an internal, local-only helper entry, before Agent flags,
// credentials or networking. It never invokes shell commands or enumerates a
// remote volume. The same entry is used by the actual-Agent test executable.
func DiskProbeRequest(args []string, out io.Writer) (int, bool) {
	if len(args) < 2 || args[1] != diskProbeVerb {
		return 0, false
	}
	if len(args) != 3 && len(args) != 4 {
		return 2, true
	}
	var reply diskProbeReply
	switch args[2] {
	case "list":
		if len(args) != 3 {
			return 2, true
		}
		mask, err := windows.GetLogicalDrives()
		if err != nil {
			return 2, true
		}
		for i := 0; i < 26; i++ {
			if mask&(1<<i) == 0 {
				continue
			}
			root := string(rune('A'+i)) + ":\\"
			if localFixedRoot(root) {
				reply.Roots = append(reply.Roots, root)
			}
		}
	case "usage":
		if len(args) != 4 || !safeLocalMount(args[3]) {
			return 2, true
		}
		usage, err := disk.UsageWithContext(context.Background(), args[3])
		if err != nil || usage.Total == 0 || usage.Used > usage.Total {
			return 2, true
		}
		reply.Metric = &protocol.DiskMetric{Mount: args[3], Filesystem: usage.Fstype, TotalBytes: usage.Total, UsedBytes: usage.Used, UsagePercent: clampPercent(usage.UsedPercent)}
	default:
		return 2, true
	}
	if err := json.NewEncoder(out).Encode(reply); err != nil {
		return 2, true
	}
	return 0, true
}

func localFixedRoot(root string) bool {
	if len(root) != 3 || root[0] < 'A' || root[0] > 'Z' || root[1:] != ":\\" {
		return false
	}
	p, _ := windows.UTF16PtrFromString(root)
	if windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return false
	}
	name, _ := windows.UTF16PtrFromString(root[:2])
	buf := make([]uint16, 1024)
	if _, err := windows.QueryDosDevice(name, &buf[0], uint32(len(buf))); err != nil {
		return false
	}
	// Reject network redirectors, SUBST/UNC aliases and unclassified devices.
	// This is a DOS-device metadata query, not GetVolumeInformation or a disk scan.
	return strings.HasPrefix(strings.ToLower(windows.UTF16ToString(buf)), `\device\harddiskvolume`)
}

func safeLocalMount(mount string) bool {
	if len(mount) < 3 || len(mount) > 1024 || strings.ContainsAny(mount, "\x00\r\n") || strings.HasPrefix(mount, `\\`) {
		return false
	}
	clean := filepath.Clean(mount)
	volume := filepath.VolumeName(clean)
	if len(volume) != 2 || clean != mount && mount != volume+`\` {
		return false
	}
	root := strings.ToUpper(volume) + `\`
	if !localFixedRoot(root) {
		return false
	}
	// Do not follow local directory junctions into an unclassified/remote target.
	current := root
	for _, part := range strings.Split(strings.TrimPrefix(clean, volume+`\`), `\`) {
		if part == "" || part == "." {
			continue
		}
		if strings.Contains(part, ":") || part == ".." {
			return false
		}
		current = filepath.Join(current, part)
		p, err := windows.UTF16PtrFromString(current)
		if err != nil {
			return false
		}
		attrs, err := windows.GetFileAttributes(p)
		if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
	}
	return true
}

func scanWindowsDisks(ctx context.Context, config Config, publish func([]protocol.DiskMetric, bool)) error {
	return scanDiskProbes(ctx, config, publish, runDiskProbe)
}

type diskProbe func(context.Context, []string) ([]byte, error)

func scanDiskProbes(ctx context.Context, config Config, publish func([]protocol.DiskMetric, bool), probe diskProbe) error {
	mounts := append([]string(nil), config.Mounts...)
	incomplete := false
	if len(mounts) == 0 {
		raw, err := timedDiskProbe(ctx, []string{diskProbeVerb, "list"}, probe)
		if err != nil {
			return err
		}
		var reply diskProbeReply
		if err = decodeDiskReply(raw, &reply); err != nil || len(reply.Roots) > 26 {
			return errors.New("invalid disk discovery reply")
		}
		seen := make(map[string]bool, len(reply.Roots))
		for _, root := range reply.Roots {
			if len(root) != 3 || root[0] < 'A' || root[0] > 'Z' || root[1:] != ":\\" || seen[root] {
				return errors.New("invalid disk discovery roots")
			}
			seen[root] = true
		}
		mounts = reply.Roots
		incomplete = reply.Incomplete
	}
	if len(mounts) > 26 {
		return errors.New("too many Windows disk mounts")
	}
	var metrics []protocol.DiskMetric
	for _, mount := range mounts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		path := diskUsagePath(config.HostRoot, mount)
		if len(path) == 2 && path[1] == ':' {
			path += `\`
		}
		raw, err := timedDiskProbe(ctx, []string{diskProbeVerb, "usage", path}, probe)
		if errors.Is(err, errDiskProbeUnreaped) {
			return err
		}
		if err != nil {
			incomplete = true
			continue
		}
		var reply diskProbeReply
		if err = decodeDiskReply(raw, &reply); err != nil || reply.Metric == nil {
			incomplete = true
			continue
		}
		m := *reply.Metric
		if m.Mount != path || m.TotalBytes == 0 || m.UsedBytes > m.TotalBytes || m.UsagePercent < 0 || m.UsagePercent > 100 {
			incomplete = true
			continue
		}
		m.Mount = mount // preserve the existing logical mount labels
		metrics = append(metrics, m)
		sort.Slice(metrics, func(i, j int) bool { return metrics[i].Mount < metrics[j].Mount })
		publish(metrics, true) // partial progress survives another slow local disk
	}
	publish(metrics, incomplete)
	return nil
}
func timedDiskProbe(ctx context.Context, args []string, probe diskProbe) ([]byte, error) {
	child, cancel := context.WithTimeout(ctx, diskProbeLimit)
	defer cancel()
	return probe(child, args)
}
func decodeDiskReply(raw []byte, value *diskProbeReply) error {
	if len(raw) > diskProbeOutputLimit {
		return errors.New("disk probe output limit")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing disk probe output")
	}
	return nil
}

type diskOutput struct {
	mu       sync.Mutex
	data     []byte
	overflow bool
}

func (b *diskOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := diskProbeOutputLimit - len(b.data)
	if len(p) > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	b.data = append(b.data, p...)
	return n, nil
}
func (b *diskOutput) result() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data...), b.overflow
}

func runDiskProbe(ctx context.Context, args []string) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return runDiskProcess(ctx, exe, args)
}
func runDiskProcess(ctx context.Context, exe string, args []string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	limits.BasicLimitInformation.ActiveProcessLimit = 1
	limits.JobMemoryLimit = 128 << 20
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("WINDIR"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir()}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = diskProbeExitLimit
	stdout, stderr := new(diskOutput), new(diskOutput)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	process, openErr := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if openErr == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	} else {
		err = openErr
	}
	if err != nil {
		_ = cmd.Process.Kill()
		select {
		case <-done:
			return nil, errors.New("disk probe job assignment failed")
		case <-time.After(diskProbeExitLimit):
			return nil, errDiskProbeUnreaped
		}
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = windows.TerminateJobObject(job, 1)
		select {
		case <-done:
			err = ctx.Err()
		case <-time.After(diskProbeExitLimit):
			return nil, errDiskProbeUnreaped
		}
	}
	raw, over := stdout.result()
	_, errOver := stderr.result()
	if over || errOver {
		return nil, errors.New("disk probe output limit")
	}
	if err != nil {
		return raw, err
	}
	return raw, nil
}
