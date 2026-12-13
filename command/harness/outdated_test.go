package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// outdatedBufWriter is a minimal Writer capturing output and recording Flush.
type outdatedBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *outdatedBufWriter) Flush() error {
	b.flushed = true
	return nil
}

// outdatedFixture installs acme/scanner@1.0.0 and serves a hub whose latest
// version of it is latest.
func outdatedFixture(t *testing.T, latest string) {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	manifest := `{"plugins":{"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin","coordinate":"acme/scanner"}}}`
	if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/plugins/acme/scanner" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"namespace": "acme", "plugin_id": "scanner", "latest_version": latest,
			"releases": []map[string]any{{"version": latest}, {"version": "1.0.0"}},
		})
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
}

func runOutdatedCmd(t *testing.T, args ...string) (*outdatedBufWriter, error) {
	t.Helper()
	w := &outdatedBufWriter{}
	cmd := GetOutdatedCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetOutdatedCmd_Shape(t *testing.T) {
	cmd := GetOutdatedCmd(func() Writer { return &outdatedBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "outdated") {
		t.Errorf("unexpected Use: %q", cmd.Use)
	}
	for _, flag := range []string{"json", "exit-code"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected --%s flag", flag)
		}
	}
	if !cmd.SilenceUsage {
		t.Error("expected SilenceUsage")
	}
}

func TestOutdatedCmd_ReportsUpdate(t *testing.T) {
	outdatedFixture(t, "1.1.0")

	w, err := runOutdatedCmd(t)
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	if !strings.Contains(w.String(), "pvtr install acme/scanner@1.1.0") {
		t.Errorf("expected the update command, got:\n%s", w.String())
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
}

func TestOutdatedCmd_ExitCodeAndJSON(t *testing.T) {
	outdatedFixture(t, "1.1.0")

	w, err := runOutdatedCmd(t, "--json", "--exit-code")
	if !errors.Is(err, install.ErrUpdatesAvailable) || ExitCode(err) != TestFail {
		t.Fatalf("expected ErrUpdatesAvailable with exit code %d, got %v (%d)", TestFail, err, ExitCode(err))
	}
	var report []install.OutdatedPlugin
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(report) != 1 || report[0].Status != install.StatusUpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdatedCmd_MixedSourcesPrefersGRCStore(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.1.0":{"name":"acme/scanner","version":"1.1.0","binaryPath":"bin-gh"}` +
		`}}`
	if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runOutdatedCmd(t, "--json")
	if err != nil {
		t.Fatalf("outdated --json: %v", err)
	}
	var report []install.OutdatedPlugin
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(report) != 1 || report[0].Installed != "1.0.0" || report[0].Latest != "1.2.0" || report[0].Status != install.StatusUpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdatedCmd_NamedPlugin(t *testing.T) {
	outdatedFixture(t, "1.0.0")

	if _, err := runOutdatedCmd(t, "acme/scanner", "--exit-code"); err != nil {
		t.Errorf("expected an up-to-date plugin to pass, got %v", err)
	}
	if _, err := runOutdatedCmd(t, "acme/other"); err == nil || !strings.Contains(err.Error(), "not installed") || ExitCode(err) != BadUsage {
		t.Errorf("expected a not-installed error with exit code %d, got %v (%d)", BadUsage, err, ExitCode(err))
	}
}

func TestOutdatedCmd_ExitCodes(t *testing.T) {
	t.Run("hub lookup failure", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		viper.Set("hub-url", "http://127.0.0.1:1") // nothing listens here
		_, err := runOutdatedCmd(t, "--exit-code")
		if !errors.Is(err, install.ErrHubLookup) || ExitCode(err) != InternalError {
			t.Errorf("expected exit code %d for a failed lookup, got %v (%d)", InternalError, err, ExitCode(err))
		}
	})
	t.Run("unreadable manifest", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte("not json"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := runOutdatedCmd(t); ExitCode(err) != InternalError {
			t.Errorf("expected exit code %d, got %v (%d)", InternalError, err, ExitCode(err))
		}
	})
	t.Run("unknown flag", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		if _, err := runOutdatedCmd(t, "--nope"); ExitCode(err) != BadUsage {
			t.Errorf("expected exit code %d, got %v (%d)", BadUsage, err, ExitCode(err))
		}
	})
	t.Run("up to date", func(t *testing.T) {
		outdatedFixture(t, "1.0.0")
		if _, err := runOutdatedCmd(t, "--exit-code"); ExitCode(err) != TestPass {
			t.Errorf("expected exit code 0, got %v (%d)", err, ExitCode(err))
		}
	})
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Errorf("ExitCode(nil) = %d", got)
	}
	if got := ExitCode(errors.New("plain")); got != 1 {
		t.Errorf("a plain error should exit 1, got %d", got)
	}
	wrapped := fmt.Errorf("context: %w", &ExitCodeError{Code: BadUsage, Err: errors.New("bad")})
	if got := ExitCode(wrapped); got != BadUsage {
		t.Errorf("a wrapped ExitCodeError should keep its code, got %d", got)
	}
	if wrapped.Error() != "context: bad" {
		t.Errorf("unexpected message %q", wrapped.Error())
	}
}
