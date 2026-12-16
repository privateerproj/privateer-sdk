package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/ocitest"
	"github.com/privateerproj/privateer-sdk/shared"
)

// bufWriter is a minimal command.Writer for tests.
type bufWriter struct{ bytes.Buffer }

func (b *bufWriter) Flush() error { return nil }

func TestGetPublishCmd_Flags(t *testing.T) {
	cmd := GetPublishCmd(func() Writer { return &bufWriter{} })
	if cmd.Use != "publish" {
		t.Errorf("Use = %q", cmd.Use)
	}
	// The producer-facing flags that survive: dist, registry, no-sync.
	for _, f := range []string{"dist", "registry", "no-sync"} {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("missing --%s flag", f)
		}
	}
	// The flags whose data now comes from the plugin manifest must be GONE.
	for _, f := range []string{"coordinate", "plugin", "evaluates", "plain-http"} {
		if cmd.Flags().Lookup(f) != nil {
			t.Errorf("--%s should have been removed (data comes from the plugin manifest)", f)
		}
	}
}

// A config that failed to load would fall back to the public hub, so publish
// refuses it before reading the dist directory or contacting anything.
func TestGetPublishCmd_RefusesAConfigThatDidNotLoad(t *testing.T) {
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	cmd := GetPublishCmd(func() Writer { return &bufWriter{} })
	cmd.SetArgs([]string{"--dist", t.TempDir()})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); !errors.Is(err, loadErr) {
		t.Fatalf("expected the config load error, got: %v", err)
	}
}

func writeStubPublishDist(t *testing.T) string {
	t.Helper()
	dist := t.TempDir()
	goos, goarch := runtime.GOOS, runtime.GOARCH
	exe := "hello"
	if goos == "windows" {
		exe = "hello.exe"
	}
	binSubdir := fmt.Sprintf("p_%s_%s", goos, goarch)
	binDir := filepath.Join(dist, binSubdir)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hc := shared.GetHandshakeConfig()
	src := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
)
var marker = %q
func main() {
	if len(os.Args) > 99 {
		fmt.Print(marker)
	}
	fmt.Print("{\"coordinate\":\"acme/hello\",\"license\":\"Apache-2.0\",\"evaluates\":[{\"catalog\":\"acme/example\",\"catalog_version\":\"2026.01\",\"requirement_ids\":[\"R1\"]}]}")
}
`, hc.MagicCookieKey+hc.MagicCookieValue)
	srcPath := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, exe)
	out, err := exec.Command("go", "build", "-o", binPath, srcPath).CombinedOutput()
	if err != nil {
		t.Fatalf("go build stub plugin: %v\n%s", err, out)
	}
	arts := []map[string]any{{
		"name": exe, "path": "dist/" + binSubdir + "/" + exe,
		"goos": goos, "goarch": goarch, "type": "Binary",
		"extra": map[string]any{"Binary": exe},
	}}
	ab, _ := json.Marshal(arts)
	if err := os.WriteFile(filepath.Join(dist, "artifacts.json"), ab, 0o644); err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(map[string]any{"version": "0.1.0", "project_name": "hello"})
	if err := os.WriteFile(filepath.Join(dist, "metadata.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	return dist
}

func TestPublishCmd_OutputAndFlushErrors(t *testing.T) {
	dist := writeStubPublishDist(t)
	writeErr := errors.New("broken pipe")
	flushErr := errors.New("output unavailable")
	for _, tc := range []struct {
		name     string
		writeErr error
		flushErr error
		wantErr  error
	}{
		{"write fails", writeErr, nil, writeErr},
		{"flush fails", nil, flushErr, flushErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			r := ocitest.New(t)
			w := &verifyBufWriter{writeErr: tc.writeErr, flushErr: tc.flushErr}
			cmd := GetPublishCmd(func() Writer { return w })
			cmd.SetArgs([]string{"--dist", dist, "--registry", r.URL()})
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			err := cmd.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if ExitCode(err) != InternalError {
				t.Errorf("exit = %d, want %d (InternalError)", ExitCode(err), InternalError)
			}
			if w.flushes != 1 {
				t.Errorf("flushes = %d, want 1", w.flushes)
			}
		})
	}
}

func TestPublishCmd_PreservesErrorWhenFlushFails(t *testing.T) {
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	flushErr := errors.New("output unavailable")
	w := &verifyBufWriter{flushErr: flushErr}
	cmd := GetPublishCmd(func() Writer { return w })
	cmd.SetArgs([]string{"--dist", t.TempDir()})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if !errors.Is(err, loadErr) || errors.Is(err, flushErr) {
		t.Fatalf("error = %v, want original loadErr without flushErr", err)
	}
	if w.flushes != 1 {
		t.Errorf("flushes = %d, want 1", w.flushes)
	}
}
