package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

func TestUpdatePrunePreservesAConcurrentReplacement(t *testing.T) {
	const name = "acme/scanner"
	old := grcEntry(name, "1.0.0")
	binDir, hub, installer := updateFixture(t, old)
	hub.details[name] = hubRecord(name, testPin, "1.1.0", "1.0.0")

	// Update has selected 1.0.0 from its original snapshot by the time it
	// calls the installer. Model another install committing before pruning.
	replacement := manifest.Plugin{
		Name: name, Version: old.Version, BinaryPath: filepath.Join("github", "scanner"),
	}
	writeTestFile(t, filepath.Join(binDir, replacement.BinaryPath), "replacement binary")
	install := func(ctx context.Context, w io.Writer, arg string) error {
		if err := manifest.Update(binDir, func(m *manifest.Manifest) error {
			m.Add(replacement)
			return nil
		}); err != nil {
			return err
		}
		return installer.install(ctx, w, arg)
	}

	var output bytes.Buffer
	err := update(t.Context(), &output, updater{hub: hub, install: install},
		UpdateOptions{Prune: true, JSON: true})
	if got := readPruneEntry(t, binDir, name, old.Version); got == nil || *got != replacement {
		t.Errorf("concurrent replacement = %+v, want %+v", got, replacement)
	}
	if data, readErr := os.ReadFile(filepath.Join(binDir, replacement.BinaryPath)); readErr != nil || string(data) != "replacement binary" {
		t.Errorf("concurrent replacement contents = %q, err = %v", data, readErr)
	}
	if !errors.Is(err, ErrUpdateFailed) {
		t.Errorf("update error = %v, want ErrUpdateFailed for incomplete prune", err)
	}
	report := decodePruneReport(t, output.Bytes())
	if report.Status != UpdateStatusUpdated || len(report.Pruned) != 0 ||
		len(report.PruneErrors) != 1 || !strings.Contains(report.PruneErrors[0], "changed") {
		t.Errorf("unexpected update report: %+v", report)
	}
}

func readPruneEntry(t *testing.T, binDir, name, version string) *manifest.Plugin {
	t.Helper()
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}
	return m.FindVersion(name, version)
}

func decodePruneReport(t *testing.T, data []byte) UpdateResult {
	t.Helper()
	var results []UpdateResult
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatalf("decoding update report %q: %v", data, err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d update results, want 1: %+v", len(results), results)
	}
	return results[0]
}

func TestUpdatePruneContinuesWithUnchangedCandidates(t *testing.T) {
	const name = "acme/scanner"
	changed := grcEntry(name, "1.0.0")
	unchanged := grcEntry(name, "1.1.0")
	pinned := grcEntry(name, "1.2.0")
	added := grcEntry(name, "1.3.0")
	binDir, hub, installer := updateFixture(t, changed, unchanged, pinned)
	hub.details[name] = hubRecord(name, testPin, "2.0.0", "1.2.0", "1.1.0", "1.0.0")
	setTargets(map[string][2]string{"pinned": {name, "v1.2.0"}})
	// The same coordinate and binary path do not imply the same installed
	// release. A reinstall can write a new digest while the update is running.
	changedBytes := "reinstalled bytes"
	changed.BinaryDigest = manifest.DigestBytes([]byte(changedBytes))
	install := func(ctx context.Context, w io.Writer, arg string) error {
		if err := installStoreBinary(ctx, binDir, changed, []byte(changedBytes)); err != nil {
			return err
		}
		if err := installStoreBinary(ctx, binDir, added, []byte("new old release")); err != nil {
			return err
		}
		return installer.install(ctx, w, arg)
	}

	var output bytes.Buffer
	err := update(t.Context(), &output, updater{hub: hub, install: install}, UpdateOptions{Prune: true, JSON: true})
	if !errors.Is(err, ErrUpdateFailed) {
		t.Fatalf("update error = %v, want ErrUpdateFailed", err)
	}
	result := decodePruneReport(t, output.Bytes())
	if got := strings.Join(result.Pruned, ","); got != "1.1.0" {
		t.Errorf("pruned %q, want only the unchanged and unpinned 1.1.0", got)
	}
	if got := strings.Join(result.Kept, ","); got != "1.2.0" {
		t.Errorf("pinned versions = %q, want 1.2.0", got)
	}
	if len(result.PruneErrors) != 1 || !strings.Contains(result.PruneErrors[0], "1.0.0: installed entry changed") {
		t.Errorf("unexpected prune errors: %v", result.PruneErrors)
	}
	keys := strings.Join(installedKeys(t, binDir), ",")
	if want := "acme/scanner@1.0.0,acme/scanner@1.2.0,acme/scanner@1.3.0,acme/scanner@2.0.0"; keys != want {
		t.Fatalf("installed = %q, want %q", keys, want)
	}
	assertBinaryContents(t, filepath.Join(binDir, changed.BinaryPath), changedBytes)
	assertBinaryContents(t, filepath.Join(binDir, pinned.BinaryPath), "#!/bin/sh\n")
	assertBinaryContents(t, filepath.Join(binDir, added.BinaryPath), "new old release")
	if _, err := os.Stat(filepath.Join(binDir, unchanged.BinaryPath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unchanged binary still exists: %v", err)
	}
}

func TestUpdatePruneRequiresReplacementFromTheUpdatedCoordinate(t *testing.T) {
	for _, coordinate := range []string{"", "other/scanner"} {
		t.Run("replacement coordinate "+coordinate, func(t *testing.T) {
			const name = "acme/scanner"
			old := grcEntry(name, "1.0.0")
			binDir, hub, _ := updateFixture(t, old)
			hub.details[name] = hubRecord(name, testPin, "1.1.0", "1.0.0")
			newEntry := grcEntry(name, "1.1.0")
			newEntry.Coordinate = coordinate
			install := func(ctx context.Context, _ io.Writer, _ string) error {
				return installStoreBinary(ctx, binDir, newEntry, []byte("different source"))
			}

			var output bytes.Buffer
			err := update(t.Context(), &output, updater{hub: hub, install: install}, UpdateOptions{Prune: true, JSON: true})
			if !errors.Is(err, ErrUpdateFailed) {
				t.Fatalf("update error = %v, want ErrUpdateFailed", err)
			}
			result := decodePruneReport(t, output.Bytes())
			if result.Status != UpdateStatusFailed || !strings.Contains(result.Reason, "records no acme/scanner@1.1.0 from acme/scanner") {
				t.Errorf("unexpected update result: %+v", result)
			}
			if len(result.Pruned) != 0 {
				t.Errorf("pruned versions without the correct replacement: %v", result.Pruned)
			}
			if entry := readPruneEntry(t, binDir, name, old.Version); entry == nil || *entry != old {
				t.Errorf("old entry changed: %+v", entry)
			}
			assertBinaryContents(t, filepath.Join(binDir, old.BinaryPath), "#!/bin/sh\n")
			assertBinaryContents(t, filepath.Join(binDir, newEntry.BinaryPath), "different source")
		})
	}
}

func TestUpdatePruneKeepsAnotherNameRecordedFromTheSameCoordinate(t *testing.T) {
	const name = "acme/scanner"
	older := grcEntry(name, "1.0.0")
	otherName := grcEntry(name, "0.9.0")
	otherName.Name = "acme/other"
	sameVersion := grcEntry(name, "0.9.0")
	sameVersion.Coordinate = ""
	sameVersion.BinaryPath = filepath.Join("github", "scanner")
	binDir, hub, installer := updateFixture(t, older, otherName, sameVersion)
	hub.details[name] = hubRecord(name, testPin, "1.2.0", "1.0.0", "0.9.0")

	results, err := runUpdateJSON(t, hub, installer, UpdateOptions{Plugins: []string{name}, Prune: true})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if got := strings.Join(results[0].Pruned, ","); got != "1.0.0" {
		t.Errorf("pruned versions = %q, want 1.0.0", got)
	}
	for _, want := range []manifest.Plugin{otherName, sameVersion} {
		if got := readPruneEntry(t, binDir, want.Name, want.Version); got == nil || *got != want {
			t.Errorf("entry for %s@%s = %+v, want %+v", want.Name, want.Version, got, want)
		}
		assertBinaryContents(t, filepath.Join(binDir, want.BinaryPath), "#!/bin/sh\n")
	}
}

func TestUpdatePruneKeepsFilesReferencedByRemainingVersions(t *testing.T) {
	const name = "acme/scanner"
	older := grcEntry(name, "1.0.0")
	anotherOlder := grcEntry(name, "1.1.0")
	anotherOlder.BinaryPath = older.BinaryPath
	pinned := grcEntry(name, "1.2.0")
	pinned.BinaryPath = older.BinaryPath
	binDir, hub, installer := updateFixture(t, older, anotherOlder, pinned)
	hub.details[name] = hubRecord(name, testPin, "2.0.0", "1.2.0")
	setTargets(map[string][2]string{"pinned": {name, "1.2.0"}})

	results, err := runUpdateJSON(t, hub, installer, UpdateOptions{Prune: true})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if got := strings.Join(results[0].Pruned, ","); got != "1.0.0,1.1.0" {
		t.Errorf("pruned versions = %q, want 1.0.0,1.1.0", got)
	}
	if got := strings.Join(results[0].Kept, ","); got != "1.2.0" {
		t.Errorf("kept versions = %q, want 1.2.0", got)
	}
	assertBinaryContents(t, filepath.Join(binDir, pinned.BinaryPath), "#!/bin/sh\n")
}

func TestCommitRemovalsKeepsManifestEntriesAndFilesOnSaveError(t *testing.T) {
	old := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{old})
	current, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(binDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	removals, err := planUninstall(current, root, binDir, old.Name, old.Version, false)
	if err != nil {
		t.Fatal(err)
	}

	// Put a directory at the manifest path so publication fails regardless
	// of the account running the test or the directory's permission bits.
	manifestPath := filepath.Join(binDir, "plugins.json")
	if err := os.Rename(manifestPath, manifestPath+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manifestPath, 0o755); err != nil {
		t.Fatal(err)
	}
	committed, err := commitRemovals(current, root, binDir, removals)
	if committed || err == nil {
		t.Fatalf("committed = %t, err = %v, want a failed save", committed, err)
	}
	if entry := current.FindVersion(old.Name, old.Version); entry == nil || *entry != old {
		t.Errorf("in-memory entry was not restored: %+v", entry)
	}
	assertBinaryContents(t, filepath.Join(binDir, old.BinaryPath), "#!/bin/sh\n")
}

func TestUpdatePruneNamesCandidatesWhenStoreLockFails(t *testing.T) {
	const name = "acme/scanner"
	for _, tc := range []struct {
		name string
		pins []ConfigPin
		want string
	}{
		{name: "all candidates", want: "1.0.0, 1.1.0: locking plugin store "},
		{name: "pinned version omitted", pins: []ConfigPin{{Target: "legacy", Version: "1.0.0"}}, want: "1.1.0: locking plugin store "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binDir := setupInstalled(t, []manifest.Plugin{
				grcEntry(name, "1.0.0"),
				grcEntry(name, "1.1.0"),
				grcEntry(name, "1.2.0"),
			})
			snapshot, err := manifest.Load(binDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(binDir, ".plugins.lock"), 0o755); err != nil {
				t.Fatal(err)
			}
			result := UpdateResult{Name: name, To: "1.2.0", coordinate: name}
			prune(t.Context(), binDir, snapshot, &result, tc.pins, false)

			if len(result.Pruned) != 0 || len(result.PruneErrors) != 1 ||
				!strings.HasPrefix(result.PruneErrors[0], tc.want) {
				t.Errorf("pruned = %v, errors = %v, want one error prefixed with %q", result.Pruned, result.PruneErrors, tc.want)
			}
			if got := installedKeys(t, binDir); len(got) != 3 {
				t.Errorf("lock failure changed the manifest: %v", got)
			}
		})
	}
}
