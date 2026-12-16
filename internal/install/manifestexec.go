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

// maxManifestOutput caps the stdout runManifest keeps. A publish manifest is a
// few KiB of JSON; a plugin printing without end (a debug build, a loop) would
// otherwise fill memory until the timeout.
const maxManifestOutput = 4 << 20

// maxManifestDetail caps the stderr tail that goes into an error message.
const maxManifestDetail = 2 << 10

// errManifestTooLarge is the error cappedWriter gives once a plugin has printed
// more than its limit.
var errManifestTooLarge = errors.New("output exceeds the size limit")

// cappedWriter keeps what is written to it up to max bytes. Past that it stops
// the plugin by calling stop, because a plugin blocked writing to a full pipe
// would otherwise only end at the timeout.
type cappedWriter struct {
	buf  bytes.Buffer
	max  int
	stop context.CancelFunc
	over bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		w.over = true
		w.stop()
		return 0, errManifestTooLarge
	}
	return w.buf.Write(p)
}

// tailWriter keeps the last max bytes written to it and never fails, so a
// chatty plugin is not blocked on stderr.
type tailWriter struct {
	buf       []byte
	max       int
	truncated bool
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	if len(w.buf) > w.max {
		w.buf = w.buf[len(w.buf)-w.max:]
		w.truncated = true
	}
	return len(p), nil
}

// detail is the captured text for an error message: trimmed, and marked when
// the start of it was dropped.
func (w *tailWriter) detail() string {
	text := strings.TrimSpace(string(w.buf))
	if w.truncated && text != "" {
		return "..." + text
	}
	return text
}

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
	stdout := &cappedWriter{max: maxManifestOutput, stop: cancel}
	stderr := &tailWriter{max: maxManifestDetail}

	cmd := exec.CommandContext(ctx, hostBinaryPath, append([]string{pluginkit.PublishManifestCommand}, flags...)...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = manifestWaitDelay
	runErr := cmd.Run()
	// The size limit is checked first, whatever Run said. It stopped reading
	// stdout, so what is in the buffer is cut short, and no exit status, not
	// even a clean one, makes it a manifest.
	if stdout.over {
		return zero, fmt.Errorf("%s %s: %w (%d bytes)", filepath.Base(hostBinaryPath), pluginkit.PublishManifestCommand, errManifestTooLarge, maxManifestOutput)
	}
	// A plugin that exits 0 but leaves a helper holding its output makes Run
	// report ErrWaitDelay once the delay passes. Everything it printed before
	// exiting is already in stdout, so that is not a failure.
	if err := runErr; err != nil && !errors.Is(err, exec.ErrWaitDelay) {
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
		if detail := stderr.detail(); detail != "" {
			return zero, fmt.Errorf("%s %s: %w: %s", filepath.Base(hostBinaryPath), pluginkit.PublishManifestCommand, err, detail)
		}
		return zero, fmt.Errorf("%s %s: %w", filepath.Base(hostBinaryPath), pluginkit.PublishManifestCommand, err)
	}
	var m pluginkit.PublishManifest
	if err := json.Unmarshal(bytes.TrimSpace(stdout.buf.Bytes()), &m); err != nil {
		return zero, fmt.Errorf("decoding publish manifest JSON: %w", err)
	}
	return m, nil
}
