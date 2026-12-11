package install

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzParseCoordinate checks the guarantees the installer relies on when it
// turns a user-typed coordinate into directory names under the binaries dir.
func FuzzParseCoordinate(f *testing.F) {
	for _, seed := range []string{
		"ossf/pvtr-github-repo",
		"ossf/pvtr-github-repo@v1.4.0",
		"ossf/pvtr-github-repo@1.4.0+build.7",
		"  ossf / pvtr-github-repo @ v2 ",
		"Local/x", "CATALOGS/x", "local/x@1",
		"../x", "ossf/..", "ossf/a/b", "/x", "x/", "@1", "",
		"ossf/x@", "ossf/x@@1", "ossf/x@../../etc",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, arg string) {
		namespace, pluginID, version, err := parseCoordinate(arg)
		if (ValidateCoordinate(arg) == nil) != (err == nil) {
			t.Fatalf("ValidateCoordinate and parseCoordinate disagree on %q", arg)
		}
		if err != nil {
			return
		}
		for name, seg := range map[string]string{"namespace": namespace, "plugin id": pluginID} {
			if !validNameSegmentRegex.MatchString(seg) {
				t.Fatalf("accepted %q with invalid %s %q", arg, name, seg)
			}
		}
		if checkReservedNamespace(namespace) != nil {
			t.Fatalf("accepted %q in reserved namespace %q", arg, namespace)
		}
		rel := filepath.Join(namespace, pluginID)
		if _, err := pathInBinariesDir("bin", rel); err != nil {
			t.Fatalf("accepted %q but %q is not inside the binaries dir: %v", arg, rel, err)
		}
		if normalizeVersion(version) != version {
			t.Fatalf("version %q from %q is not normalized", version, arg)
		}

		// Writing the parsed coordinate back out must parse to the same parts.
		canonical := namespace + "/" + pluginID
		if version != "" {
			canonical += "@" + version
		}
		ns2, id2, v2, err := parseCoordinate(canonical)
		if err != nil || ns2 != namespace || id2 != pluginID || v2 != version {
			t.Fatalf("%q parsed to %q/%q@%q, but its canonical form %q parsed to %q/%q@%q (err %v)",
				arg, namespace, pluginID, version, canonical, ns2, id2, v2, err)
		}
	})
}

// FuzzNormalizeVersion checks that normalizing a version is idempotent and
// only ever removes a single leading "v" before a digit.
func FuzzNormalizeVersion(f *testing.F) {
	for _, seed := range []string{"v1.4.0", "1.4.0", "vv1", "v", "vnext", "V1", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, v string) {
		got := normalizeVersion(v)
		if normalizeVersion(got) != got {
			t.Fatalf("normalizeVersion is not idempotent on %q: %q then %q", v, got, normalizeVersion(got))
		}
		if got != v && "v"+got != v {
			t.Fatalf("normalizeVersion(%q) = %q changed more than a leading v", v, got)
		}
	})
}

// FuzzPathInBinariesDir checks that every path the install and uninstall code
// accepts stays inside the binaries directory.
func FuzzPathInBinariesDir(f *testing.F) {
	for _, seed := range []string{
		"ossf/x/1.0.0/x", "..", "../x", "a/../../x", "/etc/passwd", ".", "",
		"a/./b", `a\..\..\x`, "C:/x", "a//b",
	} {
		f.Add(seed)
	}
	base := filepath.Join(f.TempDir(), "bin")
	f.Fuzz(func(t *testing.T, p string) {
		clean, err := pathInBinariesDir(base, p)
		if err != nil {
			return
		}
		full := filepath.Join(base, clean)
		rel, err := filepath.Rel(base, full)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("pathInBinariesDir accepted %q, which resolves to %q outside %q", p, full, base)
		}
	})
}
