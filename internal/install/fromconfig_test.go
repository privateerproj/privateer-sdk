package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// configureServices sets the viper state missingFromConfig reads: an empty
// binaries dir (so no plugin is installed) and two services requesting
// different plugins, one version-pinned. It resets viper afterwards so tests
// don't leak.
func configureServices(t *testing.T) {
	t.Helper()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"svc-a": map[string]interface{}{"plugin": "acme/alpha"},
		"svc-b": map[string]interface{}{"plugin": "acme/beta", "version": "1.2.0"},
	})
}

// Config pins a version with the version key only. A pin in the plugin field
// is refused before anything is installed, and a targeted run checks only the
// named service, so an unrelated broken entry does not block it.
func TestMissingFromConfig_RejectsVersionPinInPluginField(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"good": map[string]interface{}{"plugin": "acme/alpha"},
		"bad":  map[string]interface{}{"plugin": "acme/beta@1.2.0"},
	})

	_, err := missingFromConfig("")
	want := `plugin "acme/beta@1.2.0": put the version in version: 1.2.0`
	if err == nil || err.Error() != want {
		t.Errorf("missingFromConfig(\"\") error = %v, want %q", err, want)
	}

	got, err := missingFromConfig("good")
	if err != nil {
		t.Fatalf("targeted lookup hit another service's invalid plugin field: %v", err)
	}
	if len(got) != 1 || got[0] != "acme/alpha" {
		t.Errorf("missingFromConfig(\"good\") = %v, want [acme/alpha]", got)
	}
}

// ReadConfig logs a config it cannot read and carries on. FromConfig must not
// then install nothing and report success.
func TestFromConfigRefusesAConfigThatDidNotLoad(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	err := FromConfig(context.Background(), io.Discard, "")
	if err == nil {
		t.Fatal("FromConfig accepted a config that did not load")
	}
	if !strings.Contains(err.Error(), "could not be read") || !strings.Contains(err.Error(), "parse error") {
		t.Errorf("error = %v, want it to name the read failure and its cause", err)
	}
	// Callers map the sentinel to a usage exit code; the recorded error stays
	// matchable for anyone who wants the cause.
	if !errors.Is(err, ErrConfigUnreadable) {
		t.Errorf("error = %v, want it to match ErrConfigUnreadable", err)
	}
	if !errors.Is(err, loadErr) {
		t.Errorf("error = %v, want it to match the recorded load error", err)
	}
}

// With no config file loaded and no services configured, FromConfig must refuse
// rather than silently succeeding as if everything were up to date.
func TestFromConfigRefusesWhenNoConfigFileExists(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	err := FromConfig(context.Background(), io.Discard, "")
	if err == nil {
		t.Fatal("FromConfig with no config file returned nil, want ErrConfigUnreadable")
	}
	if !errors.Is(err, ErrConfigUnreadable) {
		t.Errorf("error = %v, want it to match ErrConfigUnreadable", err)
	}
	if !strings.Contains(err.Error(), "no config file found") {
		t.Errorf("error = %q, want it to mention no config file found", err.Error())
	}
}

// A valid config file with no services configured remains a no-op.
func TestFromConfigEmptyConfigFileIsANoOp(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	cfgPath := t.TempDir() + "/config.yml"
	viper.SetConfigFile(cfgPath)

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatalf("FromConfig with empty config file = %v, want nil", err)
	}
}

func TestMissingFromConfig_TargetScoping(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   []string
	}{
		{"empty target resolves every service", "", []string{"acme/alpha", "acme/beta@1.2.0"}},
		{"target scopes to the named service", "svc-a", []string{"acme/alpha"}},
		{"target scopes to a version-pinned service", "svc-b", []string{"acme/beta@1.2.0"}},
		{"mixed-case target matches the lowercased service key", "Svc-A", []string{"acme/alpha"}},
		{"unknown target resolves nothing", "ghost", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configureServices(t)
			got, err := missingFromConfig(tt.target)
			if err != nil {
				t.Fatalf("missingFromConfig(%q) error = %v", tt.target, err)
			}
			// Service map iteration order is nondeterministic; compare sorted.
			sort.Strings(got)
			if len(got) != len(tt.want) {
				t.Fatalf("missingFromConfig(%q) = %v, want %v", tt.target, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("missingFromConfig(%q)[%d] = %q, want %q", tt.target, i, got[i], tt.want[i])
				}
			}
		})
	}
}

// stubInstaller replaces installFromStore for one test and records what
// FromConfig asked it to install.
type stubInstaller struct {
	mu      sync.Mutex
	started []string
	running int
	peak    int
	fn      func(ctx context.Context, w io.Writer, arg string) error
}

func useStubInstaller(t *testing.T, fn func(ctx context.Context, w io.Writer, arg string) error) *stubInstaller {
	t.Helper()
	s := &stubInstaller{fn: fn}
	old := installFromStore
	installFromStore = func(ctx context.Context, w io.Writer, arg string) error {
		s.mu.Lock()
		s.started = append(s.started, arg)
		s.running++
		s.peak = max(s.peak, s.running)
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.running--
			s.mu.Unlock()
		}()
		return s.fn(ctx, w, arg)
	}
	t.Cleanup(func() { installFromStore = old })
	return s
}

func (s *stubInstaller) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.started)
}

// configureServicesWithPlugins sets n services, each requesting its own plugin,
// with nothing installed.
func configureServicesWithPlugins(t *testing.T, n int) []string {
	t.Helper()
	viper.Reset()
	configload.Record(nil)
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	services := map[string]interface{}{}
	var plugins []string
	for i := 0; i < n; i++ {
		plugin := fmt.Sprintf("acme/p%02d", i)
		services[fmt.Sprintf("svc-%02d", i)] = map[string]interface{}{"plugin": plugin}
		plugins = append(plugins, plugin)
	}
	viper.Set("services", services)
	return plugins
}

func TestFromConfig_InstallsEveryMissingPluginAndKeepsEachOnesOutputTogether(t *testing.T) {
	plugins := configureServicesWithPlugins(t, 3)
	useStubInstaller(t, func(_ context.Context, w io.Writer, arg string) error {
		for i := 0; i < 20; i++ {
			_, _ = fmt.Fprintf(w, "%s line %d\n", arg, i)
			time.Sleep(time.Millisecond)
		}
		return nil
	})

	var out bytes.Buffer
	if err := FromConfig(context.Background(), &out, ""); err != nil {
		t.Fatalf("FromConfig() = %v, want nil", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 60 {
		t.Fatalf("got %d lines, want 60", len(lines))
	}
	// Each plugin's 20 lines are one block: a plugin's name changes at most
	// twice in the whole output (three blocks), never back to an earlier one.
	var seen []string
	for _, line := range lines {
		name := strings.Fields(line)[0]
		if len(seen) == 0 || seen[len(seen)-1] != name {
			seen = append(seen, name)
		}
	}
	sort.Strings(plugins)
	sorted := slices.Clone(seen)
	sort.Strings(sorted)
	if !slices.Equal(sorted, plugins) {
		t.Errorf("blocks %v interleave: want exactly one block per plugin %v", seen, plugins)
	}
}

// The services are a map, which Go ranges over in a random order. The plugins
// to install must come out in one order, so the same config installs, prints
// and fails the same way every time.
func TestMissingFromConfig_IsInServiceNameOrder(t *testing.T) {
	plugins := configureServicesWithPlugins(t, 12)
	for i := 0; i < 50; i++ {
		got, err := missingFromConfig("")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, plugins) {
			t.Fatalf("run %d: got %v, want %v", i, got, plugins)
		}
	}
}

// Two services that request the same plugin at the same version install it
// once, and the first service in name order decides nothing else.
func TestMissingFromConfig_DeduplicatesByPluginAndVersion(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"a": map[string]interface{}{"plugin": "acme/x"},
		"b": map[string]interface{}{"plugin": "acme/x"},
		"c": map[string]interface{}{"plugin": "acme/x", "version": "v1.0.0"},
		"d": map[string]interface{}{"plugin": "acme/x", "version": "1.0.0"},
		"e": map[string]interface{}{"plugin": "acme/y"},
	})
	got, err := missingFromConfig("")
	if err != nil {
		t.Fatal(err)
	}
	// "v1.0.0" and "1.0.0" are one pin; unpinned is a different request.
	want := []string{"acme/x", "acme/x@1.0.0", "acme/y"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// When one install fails, the ones still waiting for a free slot are not
// started: the context is cancelled, so they could only fail after reaching
// for the hub. The failure is the one that is reported.
func TestFromConfig_FailureStopsStartingTheRest(t *testing.T) {
	configureServicesWithPlugins(t, 12)
	boom := errors.New("signature does not verify")

	// The failing install is one of the four holding a slot, so the other
	// three are what it waits for.
	// Only p01 to p03 count down. Were a fifth install ever started it must not
	// call Done again, which would panic on a negative counter and take the
	// whole test binary down instead of failing this test.
	holders := map[string]bool{"acme/p01": true, "acme/p02": true, "acme/p03": true}
	var others sync.WaitGroup
	others.Add(len(holders))
	stub := useStubInstaller(t, func(ctx context.Context, _ io.Writer, arg string) error {
		if arg == "acme/p00" {
			// Fail only once the other slots are taken, so the failure arrives
			// while installs are waiting to start.
			others.Wait()
			return boom
		}
		if holders[arg] {
			others.Done()
		}
		<-ctx.Done()
		return ctx.Err()
	})

	err := FromConfig(context.Background(), io.Discard, "")
	if !errors.Is(err, boom) {
		t.Fatalf("FromConfig() = %v, want the failure of acme/p00", err)
	}
	if !strings.Contains(err.Error(), "installing acme/p00: ") {
		t.Errorf("error %q does not name the plugin that failed", err)
	}
	if got := stub.calls(); len(got) != maxConcurrentInstalls {
		t.Errorf("%d installs were started (%v), want only the %d that held a slot", len(got), got, maxConcurrentInstalls)
	}
}

// A sibling woken by the failing install's cancel can return "context canceled"
// before the failing install returns its own error, and errgroup keeps the
// first one. The run must still report the failure that caused the cancel.
func TestFirstFailure_PrefersTheCauseOverASiblingsCancel(t *testing.T) {
	boom := errors.New("signature does not verify")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(fmt.Errorf("installing acme/p00: %w", boom))
	sibling := fmt.Errorf("installing acme/p01: %w", context.Canceled)

	err := firstFailure(ctx, sibling)
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "installing acme/p00: ") {
		t.Errorf("firstFailure() = %v, want the failure of acme/p00", err)
	}

	// With nothing cancelled there is no cause, so the error passed in stands.
	if got := firstFailure(context.Background(), sibling); got != sibling {
		t.Errorf("firstFailure() with no cause = %v, want %v", got, sibling)
	}
}

// The cap on concurrent installs holds however many are missing.
func TestFromConfig_NeverRunsMoreThanTheLimitAtOnce(t *testing.T) {
	configureServicesWithPlugins(t, 20)
	stub := useStubInstaller(t, func(_ context.Context, _ io.Writer, _ string) error {
		time.Sleep(5 * time.Millisecond)
		return nil
	})

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatal(err)
	}
	if got := len(stub.calls()); got != 20 {
		t.Errorf("%d installs ran, want 20", got)
	}
	if stub.peak > maxConcurrentInstalls {
		t.Errorf("%d installs ran at once, want at most %d", stub.peak, maxConcurrentInstalls)
	}
	if stub.peak < 2 {
		t.Errorf("peak concurrency was %d: installs did not overlap", stub.peak)
	}
}

// A cancelled caller starts nothing, and is told so: returning nil would let
// the autoinstall preflight carry on as if every plugin had been installed.
func TestFromConfig_CancelledContextStartsNothing(t *testing.T) {
	configureServicesWithPlugins(t, 5)
	stub := useStubInstaller(t, func(ctx context.Context, _ io.Writer, _ string) error { return ctx.Err() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := FromConfig(ctx, io.Discard, "")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("FromConfig() = %v, want an error wrapping context.Canceled", err)
	}
	if err != nil && !strings.Contains(err.Error(), "5 of 5 plugins were not started") {
		t.Errorf("error %q does not say how many plugins were left", err)
	}
	if got := stub.calls(); len(got) != 0 {
		t.Errorf("%d installs were started on a cancelled context: %v", len(got), got)
	}
}

// markInstalled records plugins as already installed in the binaries path.
func markInstalled(t *testing.T, entries ...manifest.Plugin) {
	t.Helper()
	m := &manifest.Manifest{}
	for _, e := range entries {
		m.Add(e)
	}
	if err := m.Save(viper.GetString("binaries-path")); err != nil {
		t.Fatal(err)
	}
}

// Installed plugins are left alone. An unpinned service is satisfied by any
// installed version, a pinned one only by that version.
func TestFromConfig_InstallsOnlyWhatIsMissing(t *testing.T) {
	viper.Reset()
	configload.Record(nil)
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"a": map[string]interface{}{"plugin": "acme/have"},
		"b": map[string]interface{}{"plugin": "acme/new"},
		"c": map[string]interface{}{"plugin": "acme/pinned", "version": "2.0.0"},
		"d": map[string]interface{}{"plugin": "acme/pinned-ok", "version": "v1.0.0"},
	})
	markInstalled(t,
		manifest.Plugin{Name: "acme/have", Version: "0.3.0", BinaryPath: "have"},
		manifest.Plugin{Name: "acme/pinned", Version: "1.0.0", BinaryPath: "pinned"},
		manifest.Plugin{Name: "acme/pinned-ok", Version: "1.0.0", BinaryPath: "pinned-ok"},
	)
	stub := useStubInstaller(t, func(context.Context, io.Writer, string) error { return nil })

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatal(err)
	}
	got := stub.calls()
	sort.Strings(got)
	if want := []string{"acme/new", "acme/pinned@2.0.0"}; !slices.Equal(got, want) {
		t.Errorf("installed %v, want %v", got, want)
	}
}

func TestFromConfig_NothingMissingInstallsNothing(t *testing.T) {
	plugins := configureServicesWithPlugins(t, 3)
	var entries []manifest.Plugin
	for _, p := range plugins {
		entries = append(entries, manifest.Plugin{Name: p, Version: "1.0.0", BinaryPath: strings.ReplaceAll(p, "/", "-")})
	}
	markInstalled(t, entries...)
	stub := useStubInstaller(t, func(context.Context, io.Writer, string) error { return nil })

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); len(got) != 0 {
		t.Errorf("installed %v, want nothing", got)
	}
}

// A target scopes the install to that service, matched without regard to case
// as the run's own target scoping is.
func TestFromConfig_TargetInstallsOnlyThatServicesPlugin(t *testing.T) {
	configureServicesWithPlugins(t, 4)
	stub := useStubInstaller(t, func(context.Context, io.Writer, string) error { return nil })

	if err := FromConfig(context.Background(), io.Discard, "SVC-02"); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); !slices.Equal(got, []string{"acme/p02"}) {
		t.Errorf("installed %v, want only acme/p02", got)
	}
}

// A plugin that fails has still said what it did, and the caller sees it. The
// error names the plugin and keeps the cause.
func TestFromConfig_FailedInstallKeepsItsOutputAndCause(t *testing.T) {
	configureServicesWithPlugins(t, 1)
	cause := errors.New("signer does not match the pinned identity")
	useStubInstaller(t, func(_ context.Context, w io.Writer, arg string) error {
		_, _ = fmt.Fprintf(w, "Resolving %s...\n", arg)
		return cause
	})

	var out bytes.Buffer
	err := FromConfig(context.Background(), &out, "")
	if !errors.Is(err, cause) {
		t.Fatalf("FromConfig() = %v, want it to wrap the install's error", err)
	}
	if want := "installing acme/p00: signer does not match the pinned identity"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if got := out.String(); got != "Resolving acme/p00...\n" {
		t.Errorf("output = %q, want what the install printed before failing", got)
	}
}

// A bad plugin field is the config's mistake and stops everything before
// anything is installed.
func TestFromConfig_InvalidPluginFieldInstallsNothing(t *testing.T) {
	viper.Reset()
	configload.Record(nil)
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"good": map[string]interface{}{"plugin": "acme/alpha"},
		"bad":  map[string]interface{}{"plugin": "acme/beta@1.2.0"},
	})
	stub := useStubInstaller(t, func(context.Context, io.Writer, string) error { return nil })

	if err := FromConfig(context.Background(), io.Discard, ""); err == nil {
		t.Fatal("FromConfig() = nil, want the invalid plugin field refused")
	}
	if got := stub.calls(); len(got) != 0 {
		t.Errorf("installed %v before refusing the config, want nothing", got)
	}
}

// The same plugin requested by several services is installed once.
func TestFromConfig_SharedPluginIsInstalledOnce(t *testing.T) {
	viper.Reset()
	configload.Record(nil)
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	services := map[string]interface{}{}
	for i := 0; i < 6; i++ {
		services[fmt.Sprintf("repo-%d", i)] = map[string]interface{}{"plugin": "acme/scanner", "version": "1.4.0"}
	}
	viper.Set("services", services)
	stub := useStubInstaller(t, func(context.Context, io.Writer, string) error { return nil })

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); !slices.Equal(got, []string{"acme/scanner@1.4.0"}) {
		t.Errorf("installed %v, want one install of acme/scanner@1.4.0", got)
	}
}
