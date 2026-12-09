package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// uninstallBufWriter is a minimal Writer capturing output and recording Flush.
type uninstallBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *uninstallBufWriter) Flush() error {
	b.flushed = true
	return nil
}

// installedPlugin sets up a binaries dir holding acme/scanner@1.0.0.
func installedPlugin(t *testing.T) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)

	rel := filepath.Join("acme", "scanner", "1.0.0", "scanner")
	if err := os.MkdirAll(filepath.Join(binDir, filepath.Dir(rel)), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, rel), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	manifest, err := json.Marshal(map[string]any{"plugins": map[string]any{
		"acme/scanner@1.0.0": map[string]string{"name": "acme/scanner", "version": "1.0.0", "binaryPath": rel},
	}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), manifest, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return filepath.Join(binDir, rel)
}

func runUninstallCmd(t *testing.T, args ...string) (*uninstallBufWriter, error) {
	t.Helper()
	w := &uninstallBufWriter{}
	cmd := GetUninstallCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetUninstallCmd_Shape(t *testing.T) {
	cmd := GetUninstallCmd(func() Writer { return &uninstallBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "uninstall ") {
		t.Errorf("unexpected Use: %q", cmd.Use)
	}
	for _, flag := range []string{"all", "dry-run"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected --%s flag", flag)
		}
	}
	if !cmd.SilenceUsage {
		t.Error("expected SilenceUsage so a failed uninstall does not print usage")
	}
}

func TestUninstallCmd_RemovesPlugin(t *testing.T) {
	binary := installedPlugin(t)

	w, err := runUninstallCmd(t, "acme/scanner")
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(binary); !os.IsNotExist(err) {
		t.Errorf("expected the binary to be removed, stat err: %v", err)
	}
	if !strings.Contains(w.String(), "Removed acme/scanner 1.0.0") {
		t.Errorf("unexpected output: %q", w.String())
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
}

func TestUninstallCmd_DryRunFlag(t *testing.T) {
	binary := installedPlugin(t)

	w, err := runUninstallCmd(t, "acme/scanner", "--dry-run")
	if err != nil {
		t.Fatalf("uninstall --dry-run: %v", err)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Errorf("expected --dry-run to keep the binary, stat err: %v", err)
	}
	if !strings.Contains(w.String(), "Would remove acme/scanner 1.0.0") {
		t.Errorf("unexpected output: %q", w.String())
	}
}

func TestUninstallCmd_Args(t *testing.T) {
	installedPlugin(t)
	if _, err := runUninstallCmd(t); err == nil {
		t.Error("expected an error with no plugin named")
	}
	if _, err := runUninstallCmd(t, "a/b", "c/d"); err == nil {
		t.Error("expected an error with two plugins named")
	}
	if _, err := runUninstallCmd(t, "acme/missing"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("expected a not-installed error, got %v", err)
	}
}
