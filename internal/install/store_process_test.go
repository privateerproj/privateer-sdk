package install

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

const (
	storeWorkerMode  = "PRIVATEER_TEST_STORE_MODE"
	storeFixtureName = "demo/scanner"
)

func verifiedFixturePath() string {
	return filepath.Join("demo", "scanner", "1.0.0", localFileName(runtime.GOOS, "scanner"))
}

func TestStoreCommandProcess(t *testing.T) {
	mode := os.Getenv(storeWorkerMode)
	if mode == "" {
		return
	}
	store := os.Getenv("PRIVATEER_TEST_STORE_BIN_DIR")
	viper.Set("binaries-path", store)
	ready := os.Getenv("PRIVATEER_TEST_STORE_READY")
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	switch mode {
	case "local":
		err = Local(t.Context(), io.Discard, os.Getenv("PRIVATEER_TEST_STORE_SOURCE"))
	case "verified":
		err = commitVerifiedInstall(t.Context(), io.Discard, store, storeFixtureName, verifiedFixturePath(), testVerifiedPlugin(), func() ([]error, error) {
			return nil, nil
		})
	case "uninstall":
		err = UninstallContext(t.Context(), io.Discard, storeFixtureName, UninstallOptions{})
	default:
		t.Fatalf("unknown store worker mode %q", mode)
	}
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
}

func TestStoreWriters_AcquireLockBeforeMutatingBinaries(t *testing.T) {
	for _, operation := range []string{"local", "verified", "uninstall"} {
		t.Run(operation, func(t *testing.T) {
			store := t.TempDir()
			source := filepath.Join(t.TempDir(), "scanner")
			const localData = "replacement local binary"
			if err := os.WriteFile(source, []byte(localData), 0o755); err != nil {
				t.Fatal(err)
			}
			entry := verifiedEntry(storeFixtureName, verifiedFixturePath(), testVerifiedPlugin())
			if operation == "local" {
				entry = manifest.Plugin{Name: "local/scanner", Version: "local", BinaryPath: filepath.Join("local", localFileName(runtime.GOOS, "scanner"))}
			}
			const previous = "original binary"
			entry.BinaryDigest = manifest.DigestBytes([]byte(previous))
			if err := installStoreBinary(t.Context(), store, entry, []byte(previous)); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(store, entry.BinaryPath)
			ready := filepath.Join(t.TempDir(), "ready")
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "-test.run=^TestStoreCommandProcess$")
			cmd.Env = append(os.Environ(), storeWorkerMode+"="+operation,
				"PRIVATEER_TEST_STORE_BIN_DIR="+store, "PRIVATEER_TEST_STORE_SOURCE="+source,
				"PRIVATEER_TEST_STORE_READY="+ready, "GORACE=atexit_sleep_ms=0")
			var processOutput bytes.Buffer
			cmd.Stdout, cmd.Stderr = &processOutput, &processOutput
			finished := make(chan struct{})
			var childErr error
			err = manifest.WithWriteLock(t.Context(), store, func(m *manifest.Manifest) error {
				if err := cmd.Start(); err != nil {
					return err
				}
				go func() {
					childErr = cmd.Wait()
					close(finished)
				}()
				t.Cleanup(func() {
					cancel()
					<-finished
				})
				if err := waitForStoreProcess(ctx, ready); err != nil {
					return err
				}
				select {
				case <-finished:
					t.Errorf("%s finished while another process held the lock: %v\n%s", operation, childErr, processOutput.String())
				case <-time.After(300 * time.Millisecond):
				}
				assertBinaryContents(t, dest, previous)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			<-finished
			if childErr != nil {
				t.Fatalf("worker %s: %v\n%s", operation, childErr, processOutput.String())
			}

			m, err := manifest.Load(store)
			if err != nil {
				t.Fatal(err)
			}
			got := m.FindVersion(entry.Name, entry.Version)
			if operation == "uninstall" {
				if _, err := os.Stat(dest); got != nil || !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("uninstall left entry %v or binary (stat: %v)", got, err)
				}
				return
			}
			if got == nil || got.BinaryPath != entry.BinaryPath {
				t.Fatalf("installed manifest entry = %+v", got)
			}
			want := localData
			if operation == "verified" {
				want = string(testVerifiedPlugin().Binary)
			}
			assertBinaryContents(t, dest, want)
			if got.BinaryDigest != manifest.DigestBytes([]byte(want)) {
				t.Fatalf("%s recorded an incorrect digest: %+v", operation, got)
			}
			assertNoBinaryBackup(t, dest)
		})
	}
}

func waitForStoreProcess(ctx context.Context, ready string) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
