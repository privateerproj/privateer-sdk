package command

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

type inventoryTestWriter struct {
	bytes.Buffer
	writeErr error
	flushErr error
	failAt   int
	writes   int
	flushes  int
}

func (w *inventoryTestWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writeErr != nil && w.writes >= w.failAt {
		return 0, w.writeErr
	}
	return w.Buffer.Write(p)
}

func (w *inventoryTestWriter) Flush() error {
	w.flushes++
	return w.flushErr
}

func executeInventoryList(t *testing.T, w Writer, args ...string) error {
	t.Helper()
	cmd := GetListCmd(func() Writer { return w })
	cmd.SetArgs(append([]string{}, args...))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.ExecuteContext(t.Context())
}

func inventoryFixture(t *testing.T, hubStatus int, entries ...manifest.Plugin) (string, *atomic.Int64) {
	t.Helper()
	viper.Reset()
	configload.Record(nil)
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	dir := setupMultiVersionManifest(t, entries)
	var hits atomic.Int64
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/plugins" {
			t.Errorf("unexpected hub request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(hubStatus)
		_, _ = io.WriteString(w, `{"items":[{"namespace":"acme","plugin_id":"installed"},{"namespace":"acme","plugin_id":"available"}]}`)
	}))
	t.Cleanup(hub.Close)
	viper.Set("hub-url", hub.URL)
	return dir, &hits
}

func TestListInventoryOutputFailures(t *testing.T) {
	writeErr := errors.New("inventory write failed")
	flushErr := errors.New("inventory flush failed")
	for _, mode := range []string{"default", "installed", "all", "installable"} {
		t.Run(mode, func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				failAt   int
				writeErr error
				flushErr error
			}{
				{name: "header", failAt: 1, writeErr: writeErr},
				{name: "row", failAt: 2, writeErr: writeErr},
				{name: "flush", flushErr: flushErr},
				{name: "write and flush", failAt: 1, writeErr: writeErr, flushErr: flushErr},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, hits := inventoryFixture(t, http.StatusOK, manifest.Plugin{Name: "acme/installed", Version: "1.0.0"})
					w := &inventoryTestWriter{failAt: tc.failAt, writeErr: tc.writeErr, flushErr: tc.flushErr}
					err := executeInventoryList(t, w, inventoryArgs(mode)...)
					if ExitCode(err) != InternalError {
						t.Errorf("exit = %d, want %d, error = %v", ExitCode(err), InternalError, err)
					}
					for _, cause := range []error{tc.writeErr, tc.flushErr} {
						if cause != nil && !errors.Is(err, cause) {
							t.Errorf("error = %v, want cause %v", err, cause)
						}
					}
					if w.flushes != 1 {
						t.Errorf("flushes = %d, want 1", w.flushes)
					}
					if tc.failAt != 0 && w.writes != tc.failAt {
						t.Errorf("attempted %d writes, want to stop at %d", w.writes, tc.failAt)
					}
					wantHits := int64(0)
					if mode == "all" || mode == "installable" {
						wantHits = 1
					}
					if got := hits.Load(); got != wantHits {
						t.Errorf("hub requests = %d, want %d", got, wantHits)
					}
				})
			}
		})
	}
}

func TestListInventoryManifestFailures(t *testing.T) {
	for _, mode := range []string{"default", "installed", "all", "installable"} {
		for _, invalid := range []string{"malformed JSON", "cannot read path"} {
			t.Run(fmt.Sprintf("%s/%s", mode, invalid), func(t *testing.T) {
				dir, hits := inventoryFixture(t, http.StatusOK)
				path := filepath.Join(dir, "plugins.json")
				if invalid == "malformed JSON" {
					if err := os.WriteFile(path, []byte(`{"plugins":`), 0o600); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(path, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				viper.Set("targets", map[string]any{
					"scanner": map[string]any{"plugin": "acme/installed"},
				})
				w := &inventoryTestWriter{}
				err := executeInventoryList(t, w, inventoryArgs(mode)...)
				if err == nil || ExitCode(err) != InternalError || !strings.Contains(err.Error(), "loading plugin manifest") ||
					!strings.Contains(err.Error(), path) {
					t.Errorf("exit = %d, error = %v, want a manifest failure naming %s", ExitCode(err), err, path)
				}
				if w.Len() != 0 || w.flushes != 1 {
					t.Errorf("output = %q, flushes = %d, want no inventory and one flush", w.String(), w.flushes)
				}
				if got := hits.Load(); got != 0 {
					t.Errorf("queried the hub %d times with unusable local inventory", got)
				}
			})
		}
	}
}

func inventoryArgs(mode string) []string {
	if mode == "default" {
		return nil
	}
	return []string{"--" + mode}
}

func TestListInventoryMissingManifestIsEmpty(t *testing.T) {
	for _, mode := range []string{"default", "installed", "all", "installable"} {
		t.Run(mode, func(t *testing.T) {
			dir, _ := inventoryFixture(t, http.StatusOK)
			if err := os.Remove(filepath.Join(dir, "plugins.json")); err != nil {
				t.Fatal(err)
			}
			w := &inventoryTestWriter{}
			if err := executeInventoryList(t, w, inventoryArgs(mode)...); err != nil {
				t.Fatal(err)
			}
			want := "| Plugin"
			if mode == "all" || mode == "installable" {
				want = "acme/available"
			}
			if !strings.Contains(w.String(), want) || w.flushes != 1 {
				t.Errorf("output = %q, flushes = %d, want %q and one flush", w.String(), w.flushes, want)
			}
		})
	}
}

func TestListInventoryHubFailureKeepsAllModeUsable(t *testing.T) {
	inventoryFixture(t, http.StatusServiceUnavailable, manifest.Plugin{Name: "acme/installed", Version: "1.0.0"})
	w := &inventoryTestWriter{}
	if err := executeInventoryList(t, w, "--all"); err != nil {
		t.Fatalf("--all failed to show local inventory: %v", err)
	}
	if !strings.Contains(w.String(), "acme/installed") || w.flushes != 1 {
		t.Errorf("output = %q, flushes = %d", w.String(), w.flushes)
	}
}

func TestListInventoryPreservesHubAndFlushFailures(t *testing.T) {
	inventoryFixture(t, http.StatusServiceUnavailable)
	flushErr := errors.New("inventory flush failed")
	w := &inventoryTestWriter{flushErr: flushErr}
	err := executeInventoryList(t, w, "--installable")
	if ExitCode(err) != InternalError || !errors.Is(err, flushErr) ||
		!strings.Contains(err.Error(), "loading installable plugins") {
		t.Errorf("exit = %d, error = %v, want both hub and flush failures", ExitCode(err), err)
	}
	if w.Len() != 0 || w.flushes != 1 {
		t.Errorf("output = %q, flushes = %d, want no inventory and one flush", w.String(), w.flushes)
	}
}

func TestListInventoryInstallableEmptyStateWriteFailure(t *testing.T) {
	inventoryFixture(t, http.StatusOK,
		manifest.Plugin{Name: "acme/installed", Version: "1.0.0"},
		manifest.Plugin{Name: "acme/available", Version: "1.0.0"},
	)
	writeErr := errors.New("cannot write installable empty state")
	w := &inventoryTestWriter{writeErr: writeErr, failAt: 2}
	err := executeInventoryList(t, w, "--installable")
	if ExitCode(err) != InternalError || !errors.Is(err, writeErr) {
		t.Errorf("exit = %d, error = %v, want %v", ExitCode(err), err, writeErr)
	}
	if w.String() != "Plugins that can be installed:\n" || w.flushes != 1 {
		t.Errorf("output = %q, flushes = %d, want the header and one flush", w.String(), w.flushes)
	}
}
