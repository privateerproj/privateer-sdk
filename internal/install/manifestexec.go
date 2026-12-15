package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// manifestExecTimeout bounds running the plugin's publish-manifest subcommand.
// It is the user's own freshly-built binary, so this only guards against a
// hung process, not a hostile one.
var manifestExecTimeout = 30 * time.Second

// manifestWaitDelay bounds how long runManifest keeps reading the plugin's
// output after the plugin itself has exited or been killed. A plugin that
// starts a helper process leaves it holding the plugin's stdout and stderr, so
// without a bound the read does not end until that helper does, whatever the
// timeout above says.
var manifestWaitDelay = 2 * time.Second

// RunPublishManifest runs the plugin binary's publish-manifest subcommand and
// decodes its JSON stdout. Only ever run on the user's own build (publish, or
// a --local install); install never executes bytes pulled from a registry.
func RunPublishManifest(ctx context.Context, hostBinaryPath string) (pluginkit.PublishManifest, error) {
	return runManifest(ctx, hostBinaryPath)
}

// ReadDeclaredCatalogs returns the catalogs a local plugin declares with
// AddCatalogs. It asks with --catalogs-only, which needs no Publisher or
// License, and falls back to the full manifest for plugins built before that
// flag existed.
func ReadDeclaredCatalogs(ctx context.Context, hostBinaryPath string) ([]string, error) {
	m, err := runManifest(ctx, hostBinaryPath, "--"+pluginkit.CatalogsOnlyFlag)
	// A plugin that rejects the flag exits at once, which is what the retry is
	// for. One that was stopped by the timeout or by the caller is not going to
	// answer the second question either: asking again would double the wait, or
	// start a process after the user cancelled.
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		m, err = runManifest(ctx, hostBinaryPath)
	}
	if err != nil {
		return nil, err
	}
	return m.Catalogs, nil
}

func runManifest(ctx context.Context, hostBinaryPath string, flags ...string) (pluginkit.PublishManifest, error) {
	var zero pluginkit.PublishManifest
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, manifestExecTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, hostBinaryPath, append([]string{pluginkit.PublishManifestCommand}, flags...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = manifestWaitDelay
	// A plugin that exits 0 but leaves a helper holding its output makes Run
	// report ErrWaitDelay once the delay passes. Everything it printed before
	// exiting is already in stdout, so that is not a failure.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		// A plugin stopped by the context reports "signal: killed", which says
		// nothing about why. Name the timeout, or the caller's cancellation,
		// and keep the context error so callers can tell them apart.
		if ctxErr := ctx.Err(); ctxErr != nil {
			name := filepath.Base(hostBinaryPath)
			if parent.Err() == nil {
				return zero, fmt.Errorf("%s %s did not finish within %s: %w", name, pluginkit.PublishManifestCommand, manifestExecTimeout, ctxErr)
			}
			return zero, fmt.Errorf("%s %s: %w", name, pluginkit.PublishManifestCommand, ctxErr)
		}
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return zero, fmt.Errorf("%s %s: %w: %s", filepath.Base(hostBinaryPath), pluginkit.PublishManifestCommand, err, detail)
		}
		return zero, fmt.Errorf("%s %s: %w", filepath.Base(hostBinaryPath), pluginkit.PublishManifestCommand, err)
	}
	var m pluginkit.PublishManifest
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &m); err != nil {
		return zero, fmt.Errorf("decoding publish manifest JSON: %w", err)
	}
	return m, nil
}
