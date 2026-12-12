package agentclient

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The gzip path must inject an existing, independently pinned release binary;
// it cannot silently fall through to the fixture's optional go build branch.
// Real-run exec/PID/start-clock verification remains an outer prerequisite.
func jointPinnedServer(binary, expected string) (string, error) {
	fail := errors.New("compressed capture requires an existing pinned Server binary and matching SHA256")
	decoded, err := hex.DecodeString(expected)
	if binary == "" || !filepath.IsAbs(binary) || err != nil || len(decoded) != sha256.Size || strings.ToLower(expected) != expected {
		return "", fail
	}
	before, err := os.Lstat(binary)
	if err != nil || !before.Mode().IsRegular() {
		return "", fail
	}
	f, err := os.Open(binary)
	if err != nil {
		return "", fail
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return "", fail
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", fail
	}
	ended, err := f.Stat()
	if err != nil {
		return "", fail
	}
	after, err := os.Lstat(binary)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || !os.SameFile(before, ended) || before.Size() != n || after.Size() != n || ended.Size() != n || !before.ModTime().Equal(after.ModTime()) || !before.ModTime().Equal(ended.ModTime()) || hex.EncodeToString(h.Sum(nil)) != expected {
		return "", fail
	}
	return binary, nil
}
