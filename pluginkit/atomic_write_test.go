package pluginkit

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resultsOrchestrator(dir string) *EvaluationOrchestrator {
	cfg := setBasicConfig()
	cfg.WriteDirectory = dir
	return &EvaluationOrchestrator{ServiceName: "svc", PluginName: "p", config: cfg}
}

// readUntilStopped reads path in a loop until stop is set and returns every
// distinct length of content it saw, which for a file that is only ever one of
// two sizes is how a partial write shows.
func readUntilStopped(path string, stop *atomic.Bool, accept ...[]byte) (bad [][]byte) {
	for !stop.Load() {
		data, err := os.ReadFile(path)
		if err != nil {
			continue // not there yet
		}
		ok := false
		for _, want := range accept {
			if bytes.Equal(data, want) {
				ok = true
				break
			}
		}
		if !ok {
			bad = append(bad, data[:min(len(data), 16)])
		}
	}
	return bad
}

// Rewriting a run's results into the directory of an earlier run must never
// show a reader an empty or partial file: either the earlier results or the
// new ones, whole.
func TestWriteResultsToFile_ReaderNeverSeesAPartialFile(t *testing.T) {
	dir := t.TempDir()
	o := resultsOrchestrator(dir)
	first := bytes.Repeat([]byte("a"), 2<<20)
	second := bytes.Repeat([]byte("b"), 3<<20)
	target := filepath.Join(dir, "svc", "svc.yaml")

	if err := o.writeResultsToFile("svc", first, "yaml"); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var wg sync.WaitGroup
	var bad [][]byte
	wg.Add(1)
	go func() {
		defer wg.Done()
		bad = readUntilStopped(target, &stop, first, second)
	}()
	for i := 0; i < 60; i++ {
		content := first
		if i%2 == 0 {
			content = second
		}
		if err := o.writeResultsToFile("svc", content, "yaml"); err != nil {
			t.Fatal(err)
		}
	}
	stop.Store(true)
	wg.Wait()

	if len(bad) > 0 {
		t.Fatalf("a reader saw %d partial or empty reads of the results file, first starting %q", len(bad), bad[0])
	}
}

func TestWriteResultsToFile_LeavesOnlyTheResultFile(t *testing.T) {
	dir := t.TempDir()
	o := resultsOrchestrator(dir)
	if err := o.writeResultsToFile("svc", []byte("results"), "json"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "svc"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "svc.json" {
		t.Fatalf("directory holds %v, want only svc.json", entries)
	}
	info, err := os.Stat(filepath.Join(dir, "svc", "svc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", info.Mode().Perm())
	}
}

// A write that cannot finish leaves the earlier results in place and no
// temporary file behind. A directory standing where the file goes makes the
// final rename fail after the temporary file was written.
func TestWriteResultsToFile_FailedWriteKeepsWhatWasThereAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	o := resultsOrchestrator(dir)
	blocker := filepath.Join(dir, "svc", "svc.yaml")
	if err := os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "keep"), []byte("earlier"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := o.writeResultsToFile("svc", []byte("new"), "yaml")
	if err == nil {
		t.Fatal("expected the write to fail")
	}
	if data, rerr := os.ReadFile(filepath.Join(blocker, "keep")); rerr != nil || string(data) != "earlier" {
		t.Errorf("what was there changed: %q, %v", data, rerr)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "svc"))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary file %s left behind", e.Name())
		}
	}
}

func TestFinalizeBenchmark_ReaderNeverSeesAPartialReport(t *testing.T) {
	dir := t.TempDir()
	target := BenchmarkReportPath(dir, "svc")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	earlier := bytes.Repeat([]byte("x"), 1<<20)
	if err := os.WriteFile(target, earlier, 0o640); err != nil {
		t.Fatal(err)
	}

	cfg := setBasicConfig()
	cfg.WriteDirectory = dir
	cfg.Benchmark = true

	var stop atomic.Bool
	var wg sync.WaitGroup
	var partial atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			data, err := os.ReadFile(target)
			if err != nil || len(data) == 0 {
				partial.Add(1)
				continue
			}
			// The report is JSON or the earlier filler, never cut short.
			if !bytes.Equal(data, earlier) && !bytes.HasSuffix(bytes.TrimSpace(data), []byte("}")) {
				partial.Add(1)
			}
		}
	}()
	for i := 0; i < 200; i++ {
		o := &EvaluationOrchestrator{ServiceName: "svc", PluginName: "p", config: cfg}
		o.benchmark = &BenchmarkReport{Schema: BenchmarkSchema, PluginName: "p"}
		if err := o.finalizeBenchmark(time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	stop.Store(true)
	wg.Wait()
	if n := partial.Load(); n > 0 {
		t.Fatalf("a reader saw %d empty, missing or cut-off reads of the benchmark report", n)
	}
}

// Replacing the results of an earlier run keeps the mode of that file, so a
// tighter one someone set is not loosened.
func TestWriteResultsToFile_KeepsTheModeOfEarlierResults(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not meaningful on Windows")
	}
	dir := t.TempDir()
	o := resultsOrchestrator(dir)
	target := filepath.Join(dir, "svc", "svc.yaml")
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := o.writeResultsToFile("svc", []byte("new"), "yaml"); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want the 0600 the earlier results had", info.Mode().Perm())
	}
}
