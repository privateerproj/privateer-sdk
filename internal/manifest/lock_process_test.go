package manifest

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const manifestWorkerStore = "PRIVATEER_TEST_MANIFEST_STORE"

// TestManifestWorker is the entry point for an independent manifest writer.
// Marker files let the parent put the competing writes in a fixed order.
func TestManifestWorker(t *testing.T) {
	store := os.Getenv(manifestWorkerStore)
	if store == "" {
		return
	}
	syncDir := os.Getenv("PRIVATEER_TEST_MANIFEST_SYNC")
	name := os.Getenv("PRIVATEER_TEST_MANIFEST_NAME")
	writeMarker(t, filepath.Join(syncDir, "ready"))
	err := Update(store, func(m *Manifest) error {
		m.Add(Plugin{Name: name, Version: "1.0.0", BinaryPath: name})
		writeMarker(t, filepath.Join(syncDir, "entered"))
		if os.Getenv("PRIVATEER_TEST_MANIFEST_HOLD") == "true" {
			waitForMarker(t, filepath.Join(syncDir, "release"))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("worker Update: %v", err)
	}
	writeMarker(t, filepath.Join(syncDir, "saved"))
}

type manifestWorker struct {
	cmd     *exec.Cmd
	syncDir string
	done    chan struct{}
	err     error
	output  bytes.Buffer
}

func startManifestWorker(t *testing.T, store, name string, hold bool) *manifestWorker {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	w := &manifestWorker{syncDir: t.TempDir(), done: make(chan struct{})}
	w.cmd = exec.CommandContext(ctx, bin, "-test.run=^TestManifestWorker$")
	holdValue := "false"
	if hold {
		holdValue = "true"
	}
	w.cmd.Env = append(os.Environ(), manifestWorkerStore+"="+store,
		"PRIVATEER_TEST_MANIFEST_SYNC="+w.syncDir, "PRIVATEER_TEST_MANIFEST_NAME="+name,
		"PRIVATEER_TEST_MANIFEST_HOLD="+holdValue, "GORACE=atexit_sleep_ms=0")
	w.cmd.Stdout, w.cmd.Stderr = &w.output, &w.output
	if err := w.cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() {
		w.err = w.cmd.Wait()
		close(w.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-w.done
	})
	return w
}

func (w *manifestWorker) wait(t *testing.T) {
	t.Helper()
	<-w.done
	if w.err != nil {
		t.Fatalf("manifest worker: %v\n%s", w.err, w.output.String())
	}
}

func (w *manifestWorker) marker(name string) string {
	return filepath.Join(w.syncDir, name)
}

func writeMarker(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForMarker(t *testing.T, name string) {
	t.Helper()
	if !markerWithin(t, name, 10*time.Second) {
		t.Fatalf("no marker at %s", name)
	}
}

func markerWithin(t *testing.T, name string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		_, err := os.Stat(name)
		if err == nil {
			return true
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUpdate_SeparateProcessesKeepBothEntries(t *testing.T) {
	store := t.TempDir()
	first := startManifestWorker(t, store, "local/first", true)
	waitForMarker(t, first.marker("entered"))
	second := startManifestWorker(t, store, "local/second", false)
	waitForMarker(t, second.marker("ready"))
	// A worker that could get through here saves the same old snapshot,
	// and the first worker will overwrite it when released below.
	savedEarly := markerWithin(t, second.marker("saved"), 500*time.Millisecond)
	writeMarker(t, first.marker("release"))
	first.wait(t)
	second.wait(t)

	m, err := Load(store)
	if err != nil {
		t.Fatal(err)
	}
	if savedEarly || m.FindVersion("local/first", "1.0.0") == nil || m.FindVersion("local/second", "1.0.0") == nil {
		t.Fatalf("concurrent updates lost an entry (second saved while first was open: %t): %+v", savedEarly, m.Plugins)
	}
}

func TestWithWriteLock_WaitStopsAtContextDeadline(t *testing.T) {
	store := t.TempDir()
	first := startManifestWorker(t, store, "local/first", true)
	waitForMarker(t, first.marker("entered"))

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	called := false
	err := WithWriteLock(ctx, store, func(*Manifest) error {
		called = true
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || called {
		t.Fatalf("wait err = %v, edit called = %t", err, called)
	}

	writeMarker(t, first.marker("release"))
	first.wait(t)
	err = WithWriteLock(t.Context(), store, func(m *Manifest) error {
		if m.Find("local/first") == nil {
			t.Error("writer did not load the manifest saved before lock acquisition")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("acquire after cancelled wait: %v", err)
	}
}

func TestWithWriteLock_ReleaseAfterProcessExit(t *testing.T) {
	store := t.TempDir()
	dead := startManifestWorker(t, store, "local/uncommitted", true)
	waitForMarker(t, dead.marker("entered"))
	if err := dead.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-dead.done
	if dead.err == nil {
		t.Fatal("expected the process holding the lock to exit without saving")
	}
	if _, err := os.Stat(filepath.Join(store, lockFilename)); err != nil {
		t.Fatalf("expected the persistent lock file after process exit: %v", err)
	}

	writer := startManifestWorker(t, store, "local/committed", false)
	writer.wait(t)
	m, err := Load(store)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Plugins) != 1 || m.FindVersion("local/committed", "1.0.0") == nil {
		t.Fatalf("manifest after worker termination: %+v", m.Plugins)
	}
}

func TestWithWriteLock_SeparateStoresProgressIndependently(t *testing.T) {
	first := startManifestWorker(t, t.TempDir(), "local/first", true)
	waitForMarker(t, first.marker("entered"))
	otherStore := t.TempDir()
	second := startManifestWorker(t, otherStore, "local/second", false)
	second.wait(t)
	m, err := Load(otherStore)
	if err != nil || m.FindVersion("local/second", "1.0.0") == nil {
		t.Fatalf("other store was not independently saved: %v, %v", m, err)
	}
	writeMarker(t, first.marker("release"))
	first.wait(t)
}

func TestWithWriteLock_LockFailurePreservesTheStore(t *testing.T) {
	store := t.TempDir()
	m := &Manifest{}
	m.Add(Plugin{Name: "local/keep", Version: "local", BinaryPath: "local/keep"})
	if err := m.Save(store); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(store, lockFilename), 0o700); err != nil {
		t.Fatal(err)
	}
	err := Update(store, func(*Manifest) error {
		t.Error("edit ran even though the lock file could not be opened")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "locking plugin store") {
		t.Fatalf("expected a lock error, got %v", err)
	}
	got, err := Load(store)
	if err != nil || got.Find("local/keep") == nil {
		t.Fatalf("lock error changed the manifest: %v, %v", got, err)
	}
}

func TestWithWriteLock_SharedStorePermissions(t *testing.T) {
	t.Run("creation respects umask like the manifest", func(t *testing.T) {
		store := t.TempDir()
		example := filepath.Join(store, "example")
		if err := os.WriteFile(example, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		want, err := os.Stat(example)
		if err != nil {
			t.Fatal(err)
		}
		if err := WithWriteLock(t.Context(), store, func(*Manifest) error { return nil }); err != nil {
			t.Fatal(err)
		}
		got, err := os.Stat(filepath.Join(store, lockFilename))
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode().Perm() != want.Mode().Perm() {
			t.Errorf("lock mode = %04o, want %04o", got.Mode().Perm(), want.Mode().Perm())
		}
	})

	t.Run("writer can reuse an existing read-only lock file", func(t *testing.T) {
		switch runtime.GOOS {
		case "aix", "solaris", "illumos":
			t.Skip("flock's platform defaults require a writable handle here")
		}
		store := t.TempDir()
		lockPath := filepath.Join(store, lockFilename)
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lockPath, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(lockPath, 0o600) })

		writer := startManifestWorker(t, store, "local/shared", false)
		writer.wait(t)
		m, err := Load(store)
		if err != nil {
			t.Fatal(err)
		}
		if m.FindVersion("local/shared", "1.0.0") == nil {
			t.Errorf("writer did not save its entry: %+v", m.Plugins)
		}
	})
}
