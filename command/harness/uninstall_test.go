package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/install"
)

// uninstallBufWriter is a minimal Writer capturing output and recording Flush.
type uninstallBufWriter struct {
	bytes.Buffer
	flushed  bool
	flushes  int
	flushErr error
}

func (b *uninstallBufWriter) Flush() error {
	b.flushed = true
	b.flushes++
	return b.flushErr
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

// A successful removal or dry run is not complete until its report is flushed.
func TestUninstallCmd_FlushResult(t *testing.T) {
	flushErr := errors.New("output unavailable")
	for _, tc := range []struct {
		name     string
		dryRun   bool
		flushErr error
	}{
		{"remove", false, nil},
		{"remove flush fails", false, flushErr},
		{"dry run", true, nil},
		{"dry run flush fails", true, flushErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			configload.Record(nil)
			t.Cleanup(func() { configload.Record(nil) })
			binary := installedPlugin(t)
			manifestPath := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
			before, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			w := &uninstallBufWriter{flushErr: tc.flushErr}
			cmd := GetUninstallCmd(func() Writer { return w })
			args := []string{"acme/scanner"}
			wantOutput := "Removed acme/scanner 1.0.0"
			if tc.dryRun {
				args = append(args, "--dry-run")
				wantOutput = "Would remove acme/scanner 1.0.0"
			}
			cmd.SetArgs(args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			err = cmd.Execute()
			if !errors.Is(err, tc.flushErr) {
				t.Errorf("error = %v, want %v", err, tc.flushErr)
			}
			if tc.flushErr != nil && ExitCode(err) != InternalError {
				t.Errorf("exit = %d, want %d", ExitCode(err), InternalError)
			}
			if w.flushes != 1 || !strings.Contains(w.String(), wantOutput) {
				t.Errorf("flushes = %d, output = %q; want one flush of %q", w.flushes, w.String(), wantOutput)
			}
			_, statErr := os.Stat(binary)
			if tc.dryRun {
				after, readErr := os.ReadFile(manifestPath)
				if statErr != nil || readErr != nil || !bytes.Equal(before, after) {
					t.Errorf("dry run changed the store: binary error = %v, manifest error = %v", statErr, readErr)
				}
			} else if !os.IsNotExist(statErr) {
				t.Errorf("removal did not complete: stat error = %v", statErr)
			}
		})
	}
}

func TestUninstallCmd_PreservesErrorWhenFlushFails(t *testing.T) {
	viper.Reset()
	binary := installedPlugin(t)
	loadErr := errors.New("config could not be parsed")
	configload.Record(loadErr)
	t.Cleanup(func() { configload.Record(nil) })
	flushErr := errors.New("output unavailable")
	w := &uninstallBufWriter{flushErr: flushErr}
	cmd := GetUninstallCmd(func() Writer { return w })
	cmd.SetArgs([]string{"acme/scanner"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if !errors.Is(err, loadErr) || errors.Is(err, flushErr) {
		t.Errorf("error = %v, want the original config error", err)
	}
	if ExitCode(err) != 1 {
		t.Errorf("exit = %d, want the existing uninstall error exit 1", ExitCode(err))
	}
	if w.flushes != 1 {
		t.Errorf("flushes = %d, want 1 even after an uninstall error", w.flushes)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Errorf("failed uninstall changed the binary: %v", err)
	}
}

// A plugin that is not installed is a usage error (exit 4), the same as for
// outdated and update, not a generic failure (exit 1).
func TestUninstallCmd_NotInstalledIsBadUsage(t *testing.T) {
	installedPlugin(t)

	for _, arg := range []string{"acme/missing", "acme/scanner@9.9.9"} {
		_, err := runUninstallCmd(t, arg)
		if !errors.Is(err, install.ErrNotInstalled) || ExitCode(err) != BadUsage {
			t.Errorf("uninstall %s: got %v (exit %d), want ErrNotInstalled with BadUsage", arg, err, ExitCode(err))
		}
	}
}
