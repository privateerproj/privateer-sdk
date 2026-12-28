package command

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"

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
// version again, a local one by installing the binary it came from.
func TestReinstallHint(t *testing.T) {
	hub := &manifest.Plugin{Name: "ossf/scanner", Version: "1.4.0", Coordinate: "ossf/scanner"}
	if got := reinstallHint(hub); got != "reinstall it with `pvtr install ossf/scanner@1.4.0`" {
		t.Errorf("hint for a hub install = %q", got)
	}
	local := &manifest.Plugin{Name: "local/scanner", Version: "local"}
	if got := reinstallHint(local); got != "reinstall it from its original local binary" {
		t.Errorf("hint for a local install = %q", got)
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
