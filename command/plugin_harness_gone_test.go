package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/gofrs/flock"
	hclog "github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/internal/interrupt"
	"github.com/privateerproj/privateer-sdk/shared"
)

// The tests in this file kill a harness while its plugin runs. The harness has
// to be a process of its own for that, so there are three: the test starts this
// binary as a harness, which starts it again as a plugin.
const (
	// harnessProcess runs the plugin command in harnessSpecEnv through
	// RunContext, as pvtr run does.
	harnessProcess = "harness"
	// idleHarnessProcess starts that plugin and connects to it, but never
	// asks it to run.
	idleHarnessProcess = "idle-harness"

	// sayProcess is a subprocess of a plugin. It writes a line to its stdout.
	sayProcess = "say"
	// revertSubprocessEnv makes the revert run subprocesses, and fail when one
	// does.
	revertSubprocessEnv = "SDK_TEST_PLUGIN_REVERT_SUBPROCESS"

	// harnessSpecEnv names a file holding the harnessSpec.
	harnessSpecEnv = "SDK_TEST_HARNESS_SPEC"
	// harnessIdleEnv names the file an idle harness creates once connected.
	harnessIdleEnv = "SDK_TEST_HARNESS_IDLE_FILE"
	// aliveLockEnv names a file the plugin process keeps locked. The system
	// releases the lock when the process ends, however it ends.
	aliveLockEnv = "SDK_TEST_PLUGIN_ALIVE_LOCK"
	// harnessGoneEnv names a file the test creates once the harness is dead.
	harnessGoneEnv = "SDK_TEST_PLUGIN_HARNESS_GONE_FILE"
	// secondControlEnv names a file the second control's step creates.
	secondControlEnv = "SDK_TEST_PLUGIN_SECOND_CONTROL_FILE"

	twoControlCatalog = "two-control-catalog"

	// noticeWithin bounds how long a plugin may take to notice that its
	// harness is gone. A step waits this long before it lets the run go on.
	noticeWithin = 10 * time.Second
)

// harnessSpec is the plugin command a harness process starts.
type harnessSpec struct {
	Path string
	Args []string
	Env  []string
}

// processStderr is the plugin process's own stderr. go-plugin replaces
// os.Stderr while it serves, but anything that kept the original, as the log
// package does, still writes here.
var processStderr = os.Stderr

// runHarnessProcess is the harness process. The test kills it, so it returns
// only when something went wrong.
func runHarnessProcess(mode string) int {
	data, err := os.ReadFile(os.Getenv(harnessSpecEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return InternalError
	}
	var spec harnessSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return InternalError
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Env = spec.Env
	logger := hclog.New(&hclog.LoggerOptions{Output: os.Stderr, Level: hclog.Error})
	if mode == harnessProcess {
		pkg := &PluginPkg{Name: "test/plugin", Path: spec.Path, ServiceTarget: "svc", Installed: true, Requested: true, Command: cmd}
		return RunContext(context.Background(), logger, func() []*PluginPkg { return []*PluginPkg{pkg} })
	}
	rpcClient, err := newClient(cmd, logger).Client()
	if err == nil {
		_, err = rpcClient.Dispense(shared.PluginName)
	}
	if err == nil {
		err = os.WriteFile(os.Getenv(harnessIdleEnv), nil, 0o600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return InternalError
	}
	time.Sleep(rawBusyFor)
	return InternalError
}

// holdAliveLock locks the file aliveLockEnv names, when it is set, until this
// process ends, and writes its pid next to it.
func holdAliveLock() error {
	path := os.Getenv(aliveLockEnv)
	if path == "" {
		return nil
	}
	if err := os.WriteFile(path+".pid", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	aliveLock = flock.New(path)
	return aliveLock.Lock()
}

// aliveLock keeps the lock's file from being closed by the garbage collector.
var aliveLock *flock.Flock

// outliveHarness tells the test the step is busy, waits until the test has
// killed the harness, writes to the output the harness used to read, and then
// waits for the plugin to notice. Nothing is written earlier, so a write that
// blocks or fails does so because the harness is gone.
func outliveHarness(writeTo string) error {
	if err := os.WriteFile(os.Getenv(rawBusyEnv), nil, 0o600); err != nil {
		return err
	}
	for deadline := time.Now().Add(barrierTimeout); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(os.Getenv(harnessGoneEnv)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("the test never killed the harness")
		}
	}
	switch writeTo {
	case "harness":
		// More than any pipe between the plugin and the harness holds.
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("progress\n", 1<<19))
	case "harness after a subprocess":
		// Handing os.Stderr to a subprocess calls Fd on it, which puts it in
		// blocking mode for good.
		if err := runSubprocesses(); err != nil {
			return err
		}
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("progress\n", 1<<19))
	case "process":
		_, _ = fmt.Fprintln(processStderr, "progress")
	}
	for deadline := time.Now().Add(noticeWithin); !interrupt.Received() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

// runSubprocesses runs sayProcess with the plugin's own stdout, and then with a
// writer that wraps it, as a plugin that also keeps the output does.
func runSubprocesses() error {
	var kept bytes.Buffer
	for _, out := range []io.Writer{os.Stdout, io.MultiWriter(os.Stdout, &kept)} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), pluginProcessEnv+"="+sayProcess)
		cmd.Stdout, cmd.Stderr = out, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("subprocess: %w", err)
		}
	}
	if !strings.Contains(kept.String(), "subprocess output") {
		return fmt.Errorf("subprocess output was lost: %q", kept.String())
	}
	return nil
}

func secondControlStep(any) (gemara.Result, string, gemara.ConfidenceLevel) {
	if path := os.Getenv(secondControlEnv); path != "" {
		_ = os.WriteFile(path, nil, 0o600)
	}
	return gemara.Passed, "second control ran", gemara.High
}

// ownProcessGroup makes a command start its own process group, as a shell does
// for a job, so a test can signal a harness and its plugin together. It is nil
// where there are none.
var ownProcessGroup func(*exec.Cmd)

// harnessRun is a harness process and the plugin process it started.
type harnessRun struct {
	t         *testing.T
	dir       string
	cmd       *exec.Cmd
	log       strings.Builder
	aliveLock string
}

// startHarness starts a harness process of the given mode for r's one target.
func startHarness(t *testing.T, r *processRun, mode string, env ...string) *harnessRun {
	t.Helper()
	dir := t.TempDir()
	h := &harnessRun{t: t, dir: dir, aliveLock: filepath.Join(dir, "alive")}
	r.setEnv(aliveLockEnv + "=" + h.aliveLock)
	plugin := r.pkgs[0].Command
	data, err := json.Marshal(harnessSpec{Path: plugin.Path, Args: plugin.Args[1:], Env: plugin.Env})
	if err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(dir, "spec.json")
	if err := os.WriteFile(spec, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.cmd = exec.Command(plugin.Path)
	h.cmd.Env = append(append(os.Environ(), pluginProcessEnv+"="+mode, harnessSpecEnv+"="+spec), env...)
	// A file, not a pipe: Wait would otherwise also wait for the plugin, which
	// can hold the harness's output open.
	out, err := os.Create(filepath.Join(dir, "harness.log"))
	if err != nil {
		t.Fatal(err)
	}
	h.cmd.Stdout, h.cmd.Stderr = out, out
	if ownProcessGroup != nil {
		ownProcessGroup(h.cmd)
	}
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = h.cmd.Process.Kill()
		_ = out.Close()
		h.killPlugin()
		if data, err := os.ReadFile(out.Name()); t.Failed() && err == nil {
			t.Logf("harness output:\n%s", data)
		}
	})
	return h
}

// kill kills the harness, which gets no chance to stop its plugin.
func (h *harnessRun) kill() {
	h.t.Helper()
	if err := h.cmd.Process.Kill(); err != nil {
		h.t.Fatal(err)
	}
	_ = h.cmd.Wait()
}

// pluginExited waits for the plugin process to end and reports whether it did.
func (h *harnessRun) pluginExited(within time.Duration) bool {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	lock := flock.New(h.aliveLock)
	locked, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		h.t.Fatal(err)
	}
	_ = lock.Close()
	return locked
}

// killPlugin ends a plugin process that a failed test left running.
func (h *harnessRun) killPlugin() {
	if h.pluginExited(10 * time.Millisecond) {
		return
	}
	data, err := os.ReadFile(h.aliveLock + ".pid")
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(string(data)); err == nil {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}

// When the harness dies while an invasive plugin is in a control, the plugin
// finishes that control, reverts its change, starts no other control and exits.
// What it writes meanwhile, to the harness or to its own stderr, neither blocks
// it nor ends it before the revert.
func TestRun_PluginProcessHarnessKilledRevertsChange(t *testing.T) {
	for name, writeTo := range map[string]string{
		"quiet plugin":                                  "",
		"plugin fills the pipe to the harness":          "harness",
		"plugin fills the pipe it gave to a subprocess": "harness after a subprocess",
		"plugin writes to its own closed stderr":        "process",
	} {
		t.Run(name, func(t *testing.T) {
			log := endHarnessDuringChange(t, writeTo, (*harnessRun).kill)
			if !strings.Contains(log, "harness that started this plugin has exited") {
				t.Errorf("the plugin's log does not say why it stopped:\n%s", log)
			}
		})
	}
}

// endHarnessDuringChange runs a plugin of two controls, ends its harness with
// end while the first has a change applied, and checks that the plugin stopped
// cleanly. It returns the plugin's log.
func endHarnessDuringChange(t *testing.T, writeTo string, end func(*harnessRun)) string {
	t.Helper()
	dir := t.TempDir()
	file := func(name string) string { return filepath.Join(dir, name) }
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, catalog: twoControlCatalog,
		vars: map[string]any{"outcome": "change-then-lose-harness", "write_to": writeTo},
		env: []string{"PVTR_INVASIVE=true", changeFileEnv + "=" + file("change"), rawBusyEnv + "=" + file("busy"),
			harnessGoneEnv + "=" + file("gone"), revertSubprocessEnv + "=1", secondControlEnv + "=" + file("second")}})
	h := startHarness(t, r, harnessProcess)
	waitFor(t, file("busy"), "the step applying its change", &h.log)

	end(h)
	if _, err := os.Stat(file("change")); err != nil {
		t.Fatalf("the change was not on the target when the harness died: %v", err)
	}
	if err := os.WriteFile(file("gone"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if !h.pluginExited(2 * noticeWithin) {
		t.Error("the plugin process is still running after its harness died")
	}
	if _, err := os.Stat(file("change")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the change is still on the target after the plugin stopped (stat: %v)", err)
	}
	if _, err := os.Stat(file("second")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the plugin started another control with its harness dead (stat: %v)", err)
	}
	log, err := os.ReadFile(filepath.Join(r.results, "svc", "svc.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := suiteResult(t, r, "svc"); got != "Unknown" {
		t.Errorf("suite result = %q, want Unknown for a run that was cut short; log:\n%s", got, log)
	}
	return string(log)
}

// suiteResult reads the result of the one suite in the target's results.
func suiteResult(t *testing.T, r *processRun, target string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.results, target, target+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var results struct {
		Suites []struct {
			Result string `json:"result"`
		} `json:"evaluation-suites"`
	}
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if len(results.Suites) != 1 {
		t.Fatalf("got %d suites, want 1", len(results.Suites))
	}
	return results.Suites[0].Result
}

// A plugin that does not use pluginkit cannot be told to stop early. It
// finishes its run, and then its process exits.
func TestRun_PluginProcessHarnessKilledLetsARawPluginFinish(t *testing.T) {
	busy := filepath.Join(t.TempDir(), "busy")
	r := newProcessRun(t, processTarget{name: "svc", mode: rawPlugin, env: []string{rawBusyEnv + "=" + busy, busyForEnv + "=3s"}})
	h := startHarness(t, r, harnessProcess)
	waitFor(t, busy, "the plugin entering Start", &h.log)
	started := time.Now()

	h.kill()
	if !h.pluginExited(2 * noticeWithin) {
		t.Fatal("the plugin process is still running after its harness died")
	}
	if ran := time.Since(started); ran < 2*time.Second {
		t.Errorf("the plugin was cut off %s into a 3s run", ran)
	}
}

// A plugin whose harness dies before it asks for a run exits at once.
func TestRun_PluginProcessHarnessKilledWhileIdle(t *testing.T) {
	idle := filepath.Join(t.TempDir(), "idle")
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("pass")})
	h := startHarness(t, r, idleHarnessProcess, harnessIdleEnv+"="+idle)
	waitFor(t, idle, "the harness connecting to its plugin", &h.log)

	h.kill()
	if !h.pluginExited(noticeWithin) {
		t.Fatal("the idle plugin process is still running after its harness died")
	}
	if got := r.result("svc"); got != "" {
		t.Errorf("PROC.C01.TR01 = %q, want no results: nothing asked the plugin to run", got)
	}
}
