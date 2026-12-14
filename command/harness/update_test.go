package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

func runUpdateCmd(t *testing.T, args ...string) (*outdatedBufWriter, error) {
	t.Helper()
	w := &outdatedBufWriter{}
	cmd := GetUpdateCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	return w, cmd.Execute()
}

func TestGetUpdateCmd_Shape(t *testing.T) {
	cmd := GetUpdateCmd(func() Writer { return &outdatedBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "update") || cmd.RunE == nil || !cmd.SilenceUsage {
		t.Errorf("unexpected command: Use=%q RunE=%v SilenceUsage=%v", cmd.Use, cmd.RunE != nil, cmd.SilenceUsage)
	}
	for _, flag := range []string{"dry-run", "prune", "json"} {
		if f := cmd.Flags().Lookup(flag); f == nil || f.DefValue != "false" {
			t.Errorf("expected a --%s flag defaulting to false, got %v", flag, f)
		}
	}
	for _, want := range []string{"pvtr outdated", "signer identity", "--prune", "Exit status"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("expected %q in the help text", want)
		}
	}
}

func TestUpdateCmd_DryRun(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
		"1 to update, 1 old version to prune (dry run, nothing changed).",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}
}

func TestUpdateCmd_MixedSourcesDryRunPrefersGRCStore(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.1.0":{"name":"acme/scanner","version":"1.1.0","binaryPath":"bin-gh"}` +
		`}}`
	if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}
	if strings.Contains(w.String(), "1.1.0") {
		t.Errorf("unexpected mention of GitHub Releases version 1.1.0:\n%s", w.String())
	}
}

func TestUpdateCmd_MixedSourcesDryRunNotesRetainedDefault(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.5.0":{"name":"acme/scanner","version":"1.5.0","binaryPath":"bin-gh"}` +
		`}}`
	manifestPath := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
		"  Note: version 1.5.0 from another installation source (not from grc.store) would remain installed and continue to be selected by unversioned pvtr run",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}

	w, err = runUpdateCmd(t, "--dry-run", "--json")
	if err != nil {
		t.Fatalf("update --dry-run --json: %v", err)
	}
	var results []install.UpdateResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].RetainedDefault == nil || results[0].RetainedDefault.Version != "1.5.0" {
		t.Errorf("unexpected JSON retainedDefault: %+v", results)
	}
}

func TestUpdateCmd_JSON(t *testing.T) {
	outdatedFixture(t, "1.0.0")
	w, err := runUpdateCmd(t, "--json")
	if err != nil {
		t.Fatalf("update --json: %v", err)
	}
	var results []install.UpdateResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].Status != install.UpdateStatusUpToDate {
		t.Errorf("unexpected results %+v", results)
	}
}

func TestUpdateCmd_ExitCodes(t *testing.T) {
	outdatedFixture(t, "1.2.0")

	// The test hub serves no OCI registry, so the real install fails.
	_, err := runUpdateCmd(t)
	if !errors.Is(err, install.ErrUpdateFailed) || ExitCode(err) != InternalError {
		t.Errorf("failed install: got %v (exit %d), want ErrUpdateFailed with InternalError", err, ExitCode(err))
	}

	_, err = runUpdateCmd(t, "acme/missing")
	if !errors.Is(err, install.ErrNotInstalled) || ExitCode(err) != BadUsage {
		t.Errorf("unknown plugin: got %v (exit %d), want ErrNotInstalled with BadUsage", err, ExitCode(err))
	}

	_, err = runUpdateCmd(t, "--no-such-flag")
	if ExitCode(err) != BadUsage {
		t.Errorf("bad flag: got %v (exit %d), want BadUsage", err, ExitCode(err))
	}

	outdatedFixture(t, "1.0.0")
	if _, err := runUpdateCmd(t); err != nil || ExitCode(err) != 0 {
		t.Errorf("nothing to update: got %v (exit %d), want 0", err, ExitCode(err))
	}
}

func TestUpdateExitError(t *testing.T) {
	if updateExitError(nil) != nil {
		t.Error("expected nil for nil")
	}
	for _, tt := range []struct {
		err  error
		want int
	}{
		{install.ErrUpdateFailed, InternalError},
		{install.ErrNotInstalled, BadUsage},
		{errors.New("loading plugin manifest: bad"), InternalError},
	} {
		if got := ExitCode(updateExitError(tt.err)); got != tt.want {
			t.Errorf("exit code for %v = %d, want %d", tt.err, got, tt.want)
		}
	}
}
