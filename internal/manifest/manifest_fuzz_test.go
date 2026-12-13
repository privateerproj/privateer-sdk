package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// FuzzLoad writes arbitrary bytes as plugins.json and checks that Load either
// refuses them or returns a manifest that survives a save and reload
// unchanged. A manifest that shifted on every save would make pvtr rewrite
// plugins.json differently each run.
func FuzzLoad(f *testing.F) {
	for _, seed := range []string{
		`{"plugins":{}}`,
		`{"plugins":{"ossf/x@1.0.0":{"name":"ossf/x","version":"1.0.0","binary_path":"ossf/x/1.0.0/x"}}}`,
		`{"plugins":[{"name":"ossf/x","version":"1.0.0"}]}`, // legacy array format
		`{"plugins":[{"name":"ossf/x","version":"1.0.0"},{"name":"ossf/x","version":"1.0.0"}]}`,
		`{"plugins":null}`, `{}`, `[]`, `null`, `{"plugins":"x"}`, "",
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, filename), data, 0o600); err != nil {
			t.Fatal(err)
		}
		first, err := Load(dir)
		if err != nil {
			return
		}
		if first == nil {
			t.Fatal("Load returned neither a manifest nor an error")
		}
		// The first save may normalize the file (legacy arrays become maps,
		// invalid UTF-8 becomes U+FFFD), so compare the second and third loads.
		second := saveAndLoad(t, dir, first)
		third := saveAndLoad(t, dir, second)
		if !reflect.DeepEqual(second, third) {
			t.Fatalf("manifest changed across a save and reload:\n%#v\n%#v", second, third)
		}
	})
}

func saveAndLoad(t *testing.T, dir string, m *Manifest) *Manifest {
	t.Helper()
	if err := m.Save(dir); err != nil {
		t.Fatalf("Save of a loaded manifest failed: %v", err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load of a saved manifest failed: %v", err)
	}
	return loaded
}

// FuzzCompareVersions checks that CompareVersions is a consistent comparison:
// reflexive, antisymmetric, and transitive, including across semver and
// non-semver versions.
func FuzzCompareVersions(f *testing.F) {
	for _, seed := range [][3]string{
		{"1.0.0", "v1.0.0", "1.0.1"},
		{"1.0.0-rc.1", "1.0.0", "2.0.0"},
		{"1.0.0+build", "1.0.0", "v1"},
		{"main", "nightly", "vnext"},
		{"", "v", "0"},
		{"10.0.0", "5-bad!", "9.0.0"}, // mixed kinds, from #459
	} {
		f.Add(seed[0], seed[1], seed[2])
	}

	f.Fuzz(func(t *testing.T, a, b, c string) {
		if got := CompareVersions(a, a); got != 0 {
			t.Fatalf("CompareVersions(%q, %q) = %d, want 0", a, a, got)
		}
		ab, ba := CompareVersions(a, b), CompareVersions(b, a)
		if ab != -ba {
			t.Fatalf("CompareVersions(%q, %q) = %d but CompareVersions(%q, %q) = %d", a, b, ab, b, a, ba)
		}
		if ab < -1 || ab > 1 {
			t.Fatalf("CompareVersions(%q, %q) = %d, want -1, 0 or 1", a, b, ab)
		}
		bc, ac := CompareVersions(b, c), CompareVersions(a, c)
		if ab <= 0 && bc <= 0 && ac > 0 {
			t.Fatalf("not transitive: %q <= %q <= %q but %q > %q", a, b, c, a, c)
		}
	})
}
