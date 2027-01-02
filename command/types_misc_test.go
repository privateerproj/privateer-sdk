package command

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

func TestExitCodeError_ErrorAndUnwrap(t *testing.T) {
	cause := errors.New("results directory is not readable")
	err := &ExitCodeError{Code: InternalError, Err: cause}
	if err.Error() != cause.Error() {
		t.Errorf("Error() = %q, want the cause's message %q", err.Error(), cause.Error())
	}
	if !errors.Is(err, cause) {
		t.Error("errors.Is does not reach the cause through Unwrap")
	}
}

func TestPluginErrors_Error(t *testing.T) {
	errs := &PluginErrors{Errors: []PluginError{{}, {}}}
	if got := errs.Error(); !strings.HasPrefix(got, "Service Pack Errors: [") {
		t.Errorf("Error() = %q", got)
	}
}

// The hint says how to repair an entry: a hub install by installing the same
// version again (preserving non-default --binaries-path and --hub-url flags),
// a local one by installing the binary it came from.
func TestReinstallHint(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PVTR_BINARIES_PATH", "")
	t.Setenv("PVTR_HUB_URL", "")

	hub := &manifest.Plugin{Name: "ossf/scanner", Version: "1.4.0", Coordinate: "ossf/scanner"}
	if got := reinstallHint(hub); got != "reinstall it with `pvtr install ossf/scanner@1.4.0`" {
		t.Errorf("hint for default hub install = %q", got)
	}
	local := &manifest.Plugin{Name: "local/scanner", Version: "local"}
	if got := reinstallHint(local); got != "reinstall it from its original local binary" {
		t.Errorf("hint for local install = %q", got)
	}
	if got := reinstallHint(nil); got != "reinstall it from its original local binary" {
		t.Errorf("hint for nil entry = %q", got)
	}
	noVer := &manifest.Plugin{Name: "ossf/scanner", Coordinate: "ossf/scanner"}
	if got := reinstallHint(noVer); got != "reinstall it with `pvtr install ossf/scanner`" {
		t.Errorf("hint with empty version = %q", got)
	}

	// Custom path without spaces stays unquoted; trailing slash on hub-url is trimmed.
	customSimple := filepath.Join(t.TempDir(), "plugins")
	viper.Set("binaries-path", customSimple)
	viper.Set("hub-url", "https://mirror.example.invalid/")
	wantSimple := "reinstall it with `pvtr install ossf/scanner@1.4.0 --binaries-path " + customSimple + " --hub-url https://mirror.example.invalid`"
	if got := reinstallHint(hub); got != wantSimple {
		t.Errorf("hint with simple custom flags = %q, want %q", got, wantSimple)
	}

	// Custom path with spaces is single-quoted for POSIX shells.
	customSpaces := filepath.Join(t.TempDir(), "my plugins")
	viper.Set("binaries-path", customSpaces)
	viper.Set("hub-url", "https://mirror.example.invalid")
	wantSpaces := "reinstall it with `pvtr install ossf/scanner --binaries-path " + shellQuote(customSpaces) + " --hub-url https://mirror.example.invalid`"
	if got := reinstallHint(noVer); got != wantSpaces {
		t.Errorf("hint with quoted path and empty version = %q, want %q", got, wantSpaces)
	}

	// --config pointing at the default binaries-path keeps --binaries-path because plain pvtr install ignores --config.
	viper.Reset()
	viper.Set("config", "/tmp/custom-config.yml")
	defPath := filepath.Join(home, ".privateer", "bin")
	wantConfig := "reinstall it with `pvtr install ossf/scanner@1.4.0 --binaries-path " + shellQuote(defPath) + "`"
	if got := reinstallHint(hub); got != wantConfig {
		t.Errorf("hint with --config = %q, want %q", got, wantConfig)
	}

	// Default path with custom hub keeps --hub-url and omits --binaries-path.
	viper.Reset()
	viper.Set("hub-url", "https://mirror.example.invalid")
	wantHubOnly := "reinstall it with `pvtr install ossf/scanner@1.4.0 --hub-url https://mirror.example.invalid`"
	if got := reinstallHint(hub); got != wantHubOnly {
		t.Errorf("hint with custom hub only = %q, want %q", got, wantHubOnly)
	}

	// Path-based hub URLs fall back to the placeholder; root paths still print the URL.
	viper.Set("hub-url", "https://mirror.example.invalid/team/hub")
	gotPathHub := reinstallHint(hub)
	if strings.Contains(gotPathHub, "team/hub") {
		t.Errorf("hint printed hub path: %q", gotPathHub)
	}
	if wantPathHub := "reinstall it with `pvtr install ossf/scanner@1.4.0 --hub-url <your hub URL>`"; gotPathHub != wantPathHub {
		t.Errorf("hint with path-based hub = %q, want %q", gotPathHub, wantPathHub)
	}
	if got := hubURLFlag("https://mirror.example.invalid/"); got != " --hub-url https://mirror.example.invalid/" {
		t.Errorf("hubURLFlag(root path) = %q", got)
	}

	// Coordinates and versions with shell metacharacters are single-quoted.
	viper.Reset()
	metaCoord := &manifest.Plugin{Coordinate: "ossf/a;touch $(pwned) `x`", Version: "1.4.0"}
	if got, want := reinstallHint(metaCoord), "reinstall it with `pvtr install 'ossf/a;touch $(pwned) `x`@1.4.0'`"; got != want {
		t.Errorf("hint with metacharacters = %q, want %q", got, want)
	}
	singleQuote := &manifest.Plugin{Coordinate: "ossf/scanner", Version: "1.4.0'; id; '"}
	if got, want := reinstallHint(singleQuote), "reinstall it with `pvtr install 'ossf/scanner@1.4.0'\\''; id; '\\'''`"; got != want {
		t.Errorf("hint with single quotes = %q, want %q", got, want)
	}

	// Credentials and control characters are never echoed verbatim.
	viper.Reset()
	viper.Set("binaries-path", filepath.Join(t.TempDir(), "bad\x1b[2J\npath"))
	viper.Set("hub-url", "https://user:secret@mirror.example.invalid")
	gotSanitized := reinstallHint(&manifest.Plugin{
		Coordinate: "ossf/scanner\x1b[31m",
		Version:    "1.4.0\n",
	})
	if strings.Contains(gotSanitized, "secret") {
		t.Errorf("reinstallHint leaked hub credentials: %q", gotSanitized)
	}
	if strings.ContainsAny(gotSanitized, "\x1b\n") {
		t.Errorf("reinstallHint leaked control characters: %q", gotSanitized)
	}
	if !strings.Contains(gotSanitized, "pvtr install 'ossf/scanner[31m@1.4.0'") {
		t.Errorf("hint did not keep printable coordinate/version: %q", gotSanitized)
	}
	if !strings.Contains(gotSanitized, "--hub-url <your hub URL>") {
		t.Errorf("hint did not redact hub credentials: %q", gotSanitized)
	}
}

func captureLogger() (hclog.Logger, *bytes.Buffer) {
	var out bytes.Buffer
	return hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Trace}), &out
}

// With no process to signal, interruptPlugin does nothing and does not panic:
// a plugin that never started, or one whose command was never built.
func TestInterruptPlugin_NothingToSignal(t *testing.T) {
	logger, out := captureLogger()
	interruptPlugin(logger, "svc", nil)
	interruptPlugin(logger, "svc", exec.Command("true")) // built, never started
	if out.Len() != 0 {
		t.Errorf("logged %q for a plugin that was not running", out.String())
	}
}

// A running plugin is sent an interrupt and the log says so, which is how a
// plugin built with this SDK is told to finish its control, revert and stop.
func TestInterruptPlugin_SignalsARunningPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an interrupt cannot be sent to another process on Windows")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("starting sleep: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	logger, out := captureLogger()

	interruptPlugin(logger, "svc", cmd)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "interrupt") {
			t.Errorf("the plugin ended with %v, want it ended by the interrupt", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the plugin was not stopped by the interrupt")
	}
	if want := "asked svc to stop"; !strings.Contains(out.String(), want) {
		t.Errorf("log %q does not contain %q", out.String(), want)
	}
}

// An interrupt that cannot be delivered, because the process has already
// exited, is logged at debug and the plugin is left to finish.
func TestInterruptPlugin_ProcessAlreadyGone(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skipf("running true: %v", err)
	}
	logger, out := captureLogger()

	interruptPlugin(logger, "svc", cmd)

	if got := out.String(); !strings.Contains(got, fmt.Sprintf("could not interrupt %s", "svc")) || strings.Contains(got, "asked svc to stop") {
		t.Errorf("log %q, want the failure to interrupt and no claim that the plugin was asked to stop", got)
	}
}
