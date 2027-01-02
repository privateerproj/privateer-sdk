package harness

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

func TestBenchmarkOutputAlreadyCanceledPreservesPreviousReport(t *testing.T) {
	dir := t.TempDir()
	targetDir := filepath.Join(dir, benchmarkTarget)
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(targetDir, pluginkit.BenchmarkFileName)
	const previousReport = `{"plugin-name":"previous"}`
	if err := os.WriteFile(reportPath, []byte(previousReport), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	report, code, err := runBenchmark(ctx, "unused-plugin", benchmarkTarget, dir, false, 0, io.Discard)
	if report != nil || code != Aborted || ExitCode(err) != Aborted || !errors.Is(err, context.Canceled) {
		t.Fatalf("report = %v, code = %d, err = %v", report, code, err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil || string(data) != previousReport {
		t.Fatalf("previous report = %q, err = %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, benchmarkLockFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pre-canceled benchmark touched the lock file: %v", err)
	}
}

func TestBenchmarkOutputInvalidLockPreservesPreviousReport(t *testing.T) {
	dir := t.TempDir()
	targetDir := filepath.Join(dir, benchmarkTarget)
	if err := os.MkdirAll(filepath.Join(targetDir, benchmarkLockFilename), 0o755); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(targetDir, pluginkit.BenchmarkFileName)
	if err := os.WriteFile(reportPath, []byte("previous report"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, code, err := runBenchmark(t.Context(), "unused-plugin", benchmarkTarget, dir, false, 0, io.Discard)
	if report != nil || code != InternalError || err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("report = %v, code = %d, err = %v", report, code, err)
	}
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("previous report was removed: %v", err)
	}
}

func TestBenchmarkOutputReleasesLockAfterReportRemovalError(t *testing.T) {
	dir := t.TempDir()
	reportPath := filepath.Join(dir, benchmarkTarget, pluginkit.BenchmarkFileName)
	if err := os.MkdirAll(reportPath, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(reportPath, "retained")
	if err := os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	report, code, err := runBenchmark(t.Context(), "unused-plugin", benchmarkTarget, dir, false, 0, io.Discard)
	if report != nil || code != InternalError || err == nil || !strings.Contains(err.Error(), "clearing previous benchmark report") {
		t.Fatalf("report = %v, code = %d, err = %v", report, code, err)
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}

	next := startConcurrentBenchmark(t, dir, benchmarkTarget, "next", "", false)
	next.requireReport(t, "next", benchmarkTarget)
}

func TestBenchmarkOutputReusesReadOnlyLock(t *testing.T) {
	switch runtime.GOOS {
	case "aix", "solaris", "illumos", "windows":
		t.Skip("read-only file permissions and lock open modes vary by platform")
	}
	targetDir := t.TempDir()
	path := filepath.Join(targetDir, benchmarkLockFilename)
	if err := os.WriteFile(path, nil, 0o444); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	lock, err := lockBenchmarkOutput(ctx, targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || after.Mode().Perm() != before.Mode().Perm() {
		t.Fatal("benchmark replaced the existing lock file or changed its permissions")
	}
}
