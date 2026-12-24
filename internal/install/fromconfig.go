package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configfield"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/spf13/viper"
)

// ErrConfigUnreadable marks a refusal to act on a config that did not load:
// ReadConfig only logs the failure, so callers that must not proceed check
// configload.Err and report it. An error matching it also matches the recorded
// load error under errors.Is, so a caller can inspect either.
var ErrConfigUnreadable = errors.New("config could not be read")

// configUnreadableError reports the active config did not load. Unwrap returns
// both the sentinel and the load error, so errors.Is finds either.
type configUnreadableError struct {
	path string
	err  error
}

func (e *configUnreadableError) Error() string {
	if e.path == "" {
		return fmt.Sprintf("the active config could not be read: %s", e.err)
	}
	return fmt.Sprintf("config %s could not be read: %s", e.path, e.err)
}

func (e *configUnreadableError) Unwrap() []error {
	return []error{ErrConfigUnreadable, e.err}
}

// maxConcurrentInstalls bounds how many plugins FromConfig pulls + verifies at
// once. Installs are network- and verification-bound, so a small pool gives a
// real wall-clock win in CI without hammering the registry with unbounded
// parallel pulls.
const maxConcurrentInstalls = 4

// installFromStore installs one grc.store coordinate. It is FromStore; tests
// replace it so FromConfig's scheduling can be checked without a hub.
var installFromStore = FromStore

// FromConfig installs every plugin referenced by the active config that is not
// already present in the local manifest. A non-empty target scopes that to the
// single named service: other services' plugins are neither resolved nor
// installed, so a targeted run's preflight cannot fail on an unrelated config
// entry. Each service's plugin field is the grc.store <namespace>/<plugin_id>
// coordinate, with any version pin in that service's version key; a pin in the
// plugin field itself is refused. Missing plugins are resolved against
// grc.store and installed concurrently, bounded by maxConcurrentInstalls. The
// first failure cancels the remaining installs and is returned wrapped with its
// coordinate. If ctx ends before every install has started, the plugins left
// unstarted are reported with the context's error rather than as success.
//
// It returns an error matching ErrConfigUnreadable when loading the active
// config failed, or when no config file was loaded and no services are
// configured. It is a no-op (returns nil) when a config file was loaded with
// no services configured or every requested plugin is already installed.
// Per-plugin progress is buffered and flushed to w as a single block per
// plugin, so concurrent installs never interleave their output mid-line; the
// caller owns flushing w.
//
// It reads the active config from the same viper state as the config getters, so
// the caller must have loaded config (e.g. the CLI's PersistentPreRun) before
// invoking it.
func FromConfig(ctx context.Context, w io.Writer, target string) error {
	// ReadConfig logs a config it cannot read and carries on, so the viper
	// state here may be empty because loading failed, not because the user
	// requested nothing. Installing from it would install nothing and still
	// exit 0, so refuse instead.
	if err := configload.Err(); err != nil {
		return &configUnreadableError{path: viper.ConfigFileUsed(), err: err}
	}
	if viper.ConfigFileUsed() == "" && len(config.GetServices()) == 0 {
		return &configUnreadableError{err: errors.New("no config file found")}
	}
	args, err := missingFromConfig(target)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}

	// Each install writes to its own buffer; completed buffers are flushed to w
	// under flushMu so a plugin's progress lines stay together as one block
	// instead of interleaving with another install still in flight.
	bufs := make([]bytes.Buffer, len(args))
	var flushMu sync.Mutex

	// A failed install cancels runCtx itself, before its slot is released. With
	// errgroup.WithContext the cancel only happens after the function returns,
	// and by then the slot is free: the loop could take it, see a live context
	// and start one more install that could only fail. The slots are held here
	// rather than by g.SetLimit for the same reason, so the context can be
	// checked once a slot is held.
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var g errgroup.Group
	slots := make(chan struct{}, maxConcurrentInstalls)
	started := 0
	for i, arg := range args {
		select {
		case slots <- struct{}{}:
		case <-runCtx.Done():
		}
		if runCtx.Err() != nil {
			break // leave the rest unstarted; Wait or the cause reports why
		}
		started++
		g.Go(func() error {
			defer func() { <-slots }()
			err := installFromStore(runCtx, &bufs[i], arg)
			flushMu.Lock()
			_, _ = io.Copy(w, &bufs[i])
			flushMu.Unlock()
			if err != nil {
				err = fmt.Errorf("installing %s: %w", arg, err)
				cancel(err) // before the deferred release above
				return err
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return firstFailure(runCtx, err)
	}
	if started < len(args) {
		// Nothing failed, so the caller's own context ended the run. Say so,
		// rather than return nil as if every plugin had been installed.
		return fmt.Errorf("installing from config: %d of %d plugins were not started: %w",
			len(args)-started, len(args), context.Cause(runCtx))
	}
	return nil
}

// firstFailure returns the error that ended the run. The install that failed
// first cancels runCtx with its own error as the cause before it returns, but a
// sibling woken by that cancel can return "context canceled" and reach the
// errgroup first, which keeps whichever error arrives first. The cause holds
// the real failure, so prefer it to waitErr.
func firstFailure(runCtx context.Context, waitErr error) error {
	if cause := context.Cause(runCtx); cause != nil {
		return cause
	}
	return waitErr
}

// missingFromConfig resolves the active config's services to the deduped list of
// <namespace>/<plugin_id>[@<version>] coordinates that are not yet installed.
// A target naming no configured service resolves nothing (the run itself
// reports the bad target).
func missingFromConfig(target string) ([]string, error) {
	services := config.GetServices()
	if len(services) == 0 {
		return nil, nil
	}

	m, err := manifest.Load(config.GetBinariesPath())
	if err != nil {
		return nil, fmt.Errorf("loading plugin manifest: %w", err)
	}

	// Dedupe by name@version so two services pinning the same plugin+version
	// install it once (mirrors the run-time resolver's dedupe key).
	// Go ranges over a map in a different order every time. Sorted, the same
	// config installs its plugins, prints them and reports a failure in the
	// same order on every run.
	serviceNames := slices.Sorted(maps.Keys(services))
	seen := make(map[string]bool)
	var args []string
	for _, serviceName := range serviceNames {
		// Fold case to match planRun's target scoping (command/run.go).
		if target != "" && !strings.EqualFold(serviceName, target) {
			continue
		}
		name := config.GetServicePlugin(serviceName)
		if name == "" {
			continue
		}
		if err := configfield.ValidatePlugin(name); err != nil {
			return nil, err
		}
		version := config.GetServiceVersion(serviceName)
		dedupKey := name + "@" + version
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		if installedInManifest(m, name, version) {
			continue
		}

		// The service's plugin field IS the grc.store coordinate FromStore
		// expects; append the @version pin when one is set.
		arg := name
		if version != "" {
			arg = name + "@" + version
		}
		args = append(args, arg)
	}
	return args, nil
}

// installedInManifest reports whether the requested plugin is already present:
// an exact name+version match when a version is pinned, else any installed
// version of the plugin (matching the run-time resolver's "latest installed").
func installedInManifest(m *manifest.Manifest, name, version string) bool {
	if version != "" {
		return m.FindVersion(name, version) != nil
	}
	return m.Latest(name) != nil
}
