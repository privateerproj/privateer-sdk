package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

const (
	pruneTestPlugin       = "acme/scanner"
	pruneTestOldVersion   = "1.0.0"
	pruneTestNewVersion   = "1.1.0"
	pruneWorkerMode       = "PRIVATEER_TEST_PRUNE_MODE"
	pruneWorkerDir        = "PRIVATEER_TEST_PRUNE_STATE"
	pruneWorkerStore      = "PRIVATEER_TEST_PRUNE_STORE"
	pruneProcessTimeout   = 15 * time.Second
	pruneReplacementBytes = "binary from another install"
)

// TestUpdatePruneStoreWorker models a second CLI process mutating the shared
// store. It waits inside the store lock until the updater tries to prune.
func TestUpdatePruneStoreWorker(t *testing.T) {
	mode := os.Getenv(pruneWorkerMode)
	if mode == "" {
		return
	}
	binDir := os.Getenv(pruneWorkerStore)
	state := os.Getenv(pruneWorkerDir)
	ctx, cancel := context.WithTimeout(t.Context(), pruneProcessTimeout)
	defer cancel()
	err := manifest.WithWriteLock(ctx, binDir, func(m *manifest.Manifest) error {
		if err := os.WriteFile(filepath.Join(state, "ready"), nil, 0o600); err != nil {
			return err
		}
		if err := waitForStoreProcess(ctx, filepath.Join(state, "release")); err != nil {
			return err
		}
		root, err := os.OpenRoot(binDir)
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()

		switch mode {
		case "replace old":
			// A GitHub Releases install of the same name/version reuses the
			// manifest key but writes a different binary from the hub layout.
			entry := pruneTestOtherSource()
			writeTestFile(t, filepath.Join(binDir, entry.BinaryPath), pruneReplacementBytes)
			m.Add(entry)
			return m.Save(binDir)
		case "uninstall replacement":
			removals, err := planUninstall(m, root, binDir, pruneTestPlugin, pruneTestNewVersion, false)
			if err != nil {
				return err
			}
			_, err = commitRemovals(m, root, binDir, removals)
			return err
		case "uninstall old":
			removals, err := planUninstall(m, root, binDir, pruneTestPlugin, pruneTestOldVersion, false)
			if err != nil {
				return err
			}
			_, err = commitRemovals(m, root, binDir, removals)
			return err
		default:
			return fmt.Errorf("unknown store worker mode %q", mode)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func pruneTestOtherSource() manifest.Plugin {
	return manifest.Plugin{
		Name: pruneTestPlugin, Version: pruneTestOldVersion,
		BinaryPath: filepath.Join("github", "scanner"),
	}
}

// pruneWaitingContext marks the first wait for the store lock. The test hub
// and installer do not use Done, so it is first observed after flock's initial
// nonblocking attempt. Releasing the worker then makes the updater see the
// worker's committed state without depending on a scheduling delay.
type pruneWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *pruneWaitingContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

type pruneStoreProcess struct {
	state  string
	output bytes.Buffer
	done   chan struct{}
	err    error
}

func startPruneStoreProcess(t *testing.T, mode, binDir string) *pruneStoreProcess {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), pruneProcessTimeout)
	p := &pruneStoreProcess{state: t.TempDir(), done: make(chan struct{})}
	bin, err := os.Executable()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestUpdatePruneStoreWorker$")
	cmd.Env = append(os.Environ(), pruneWorkerMode+"="+mode, pruneWorkerDir+"="+p.state,
		pruneWorkerStore+"="+binDir, "GORACE=atexit_sleep_ms=0")
	cmd.Stdout, cmd.Stderr = &p.output, &p.output
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-p.done
	})
	if err := waitForStoreProcess(ctx, filepath.Join(p.state, "ready")); err != nil {
		cancel()
		<-p.done
		t.Fatalf("waiting for store worker: %v (%v)\n%s", err, p.err, p.output.String())
	}
	return p
}

func (p *pruneStoreProcess) release() error {
	return os.WriteFile(filepath.Join(p.state, "release"), nil, 0o600)
}

func (p *pruneStoreProcess) requireSuccess(t *testing.T) {
	t.Helper()
	<-p.done
	if p.err != nil {
		t.Fatalf("store worker: %v\n%s", p.err, p.output.String())
	}
}

func TestUpdatePruneRechecksManifestAfterWaitingForAnotherProcess(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		cancel      bool
		oldPresent  bool
		newPresent  bool
		errContains string
	}{
		{mode: "replace old", oldPresent: true, newPresent: true, errContains: "changed during the update"},
		{mode: "uninstall replacement", oldPresent: true, errContains: "no longer installed"},
		{mode: "uninstall old", newPresent: true},
		{mode: "uninstall old", cancel: true, newPresent: true, errContains: "context canceled"},
	} {
		name := tc.mode
		if tc.cancel {
			name += " with canceled prune"
		}
		t.Run(name, func(t *testing.T) {
			old := grcEntry(pruneTestPlugin, pruneTestOldVersion)
			binDir, hub, installer := updateFixture(t, old)
			hub.details[pruneTestPlugin] = hubRecord(pruneTestPlugin, testPin, pruneTestNewVersion, pruneTestOldVersion)
			ctx, timeout := context.WithTimeout(t.Context(), pruneProcessTimeout)
			defer timeout()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			waitCtx := &pruneWaitingContext{Context: ctx, waiting: make(chan struct{})}
			var worker *pruneStoreProcess
			released := make(chan error, 1)
			install := func(ctx context.Context, w io.Writer, arg string) error {
				if err := installer.install(ctx, w, arg); err != nil {
					return err
				}
				worker = startPruneStoreProcess(t, tc.mode, binDir)
				go func() {
					select {
					case <-waitCtx.waiting:
						if tc.cancel {
							cancel()
						}
						released <- worker.release()
					case <-t.Context().Done():
						released <- t.Context().Err()
					}
				}()
				return nil
			}

			var output bytes.Buffer
			err := update(waitCtx, &output, updater{hub: hub, install: install}, UpdateOptions{Prune: true, JSON: true})
			select {
			case releaseErr := <-released:
				if releaseErr != nil {
					t.Fatal(releaseErr)
				}
			case <-time.After(pruneProcessTimeout):
				t.Fatal("pruning never waited for the store lock")
			}
			worker.requireSuccess(t)
			report := decodePruneReport(t, output.Bytes())
			if len(report.Pruned) != 0 || report.Status != UpdateStatusUpdated {
				t.Errorf("unexpected update report: %+v", report)
			}
			if tc.errContains != "" {
				if !errors.Is(err, ErrUpdateFailed) || !strings.Contains(strings.Join(report.PruneErrors, "\n"), tc.errContains) {
					t.Errorf("expected prune error containing %q, got %v and %+v", tc.errContains, err, report.PruneErrors)
				}
			} else if err != nil || len(report.PruneErrors) != 0 {
				t.Errorf("already removed versions should succeed: %v and %+v", err, report.PruneErrors)
			}
			gotOld := readPruneEntry(t, binDir, pruneTestPlugin, pruneTestOldVersion)
			if (gotOld != nil) != tc.oldPresent {
				t.Errorf("old entry is %+v, want present %t", gotOld, tc.oldPresent)
			}
			gotNew := readPruneEntry(t, binDir, pruneTestPlugin, pruneTestNewVersion)
			if (gotNew != nil) != tc.newPresent {
				t.Errorf("new entry is %+v, want present %t", gotNew, tc.newPresent)
			}
			if tc.mode == "replace old" {
				replacement := pruneTestOtherSource()
				if gotOld == nil || *gotOld != replacement {
					t.Errorf("replacement entry is %+v, want %+v", gotOld, replacement)
				}
				assertBinaryContents(t, filepath.Join(binDir, replacement.BinaryPath), pruneReplacementBytes)
			}
			oldPath := filepath.Join(binDir, old.BinaryPath)
			if tc.mode == "uninstall old" {
				if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("second process left old binary: %v", err)
				}
			} else {
				assertBinaryContents(t, oldPath, "#!/bin/sh\n")
			}
		})
	}
}
