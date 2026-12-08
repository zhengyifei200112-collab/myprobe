package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhengyifei200112-collab/myprobe/internal/agentgateway"
	"github.com/zhengyifei200112-collab/myprobe/internal/auth"
	"github.com/zhengyifei200112-collab/myprobe/internal/config"
	"github.com/zhengyifei200112-collab/myprobe/internal/releasecheck"
	"github.com/zhengyifei200112-collab/myprobe/internal/store"
)

// This exercises the actual create/rotate Token entry and embedded UI. Public
// release responses are owned synthetic data; no upstream request is sent.
func TestAgentInstallEntryLiveBrowser(t *testing.T) {
	if os.Getenv("MYPROBE_TEST_INSTALL_ENTRY_BROWSER") != "1" {
		t.Skip("opt-in actual Agent install entry UI")
	}
	for _, item := range []struct{ name, version string }{
		{"candidate", "candidate-install-entry-local"}, {"stable", "v1.2.3"}, {"missing", ""}, {"settings", "candidate-install-entry-local"},
	} {
		t.Run(item.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			db, err := store.Open(ctx, filepath.Join(networkQualityAPIFixtureDir(t), "install-entry-"+item.name+".db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			a := auth.New(db, time.Hour)
			if _, err = a.Bootstrap(ctx, "admin", "local-install-entry-fixture-only"); err != nil {
				t.Fatal(err)
			}
			checker := releasecheck.New(ctx, false, releaseTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"tag_name":"v1.2.4","published_at":"2026-01-01T00:00:00Z"}`))}, nil
			}))
			hub := agentgateway.NewHub()
			api := New(config.Config{}, db, a, agentgateway.New(db, hub), hub, WithReleaseChecker(checker), WithRuntimeIdentity(item.version, time.Now()))
			server := httptest.NewServer(api.Handler())
			defer server.Close()
			command := exec.CommandContext(ctx, "node", "../../scripts/agent-install-entry-browser.cjs")
			command.Env = append(os.Environ(), "UI_BASE_URL="+server.URL, "QA_INSTALL_CASE="+item.name)
			output, err := command.CombinedOutput()
			t.Log(string(output))
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
