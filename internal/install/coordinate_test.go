package install

import (
	"fmt"
	"testing"
)

func TestParseCoordinate(t *testing.T) {
	cases := []struct {
		name    string
		arg     string
		coord   string
		version string
		wantErr bool
	}{
		{"ns/id latest", "ossf/pvtr-github-repo", "ossf/pvtr-github-repo", "", false},
		{"ns/id pinned", "ossf/pvtr-github-repo@1.4.0", "ossf/pvtr-github-repo", "1.4.0", false},
		{"surrounding space trimmed", "  finos-ccc/ccc-evaluator @ 2.1.0 ", "finos-ccc/ccc-evaluator", "2.1.0", false},
		{"internal space in id rejected", "ns/bad id@1.0", "", "", true},
		{"finos pin", "finos-ccc/ccc-evaluator@2.1.0", "finos-ccc/ccc-evaluator", "2.1.0", false},
		// grc.store has NO default namespace — a bare name is a clear error, not
		// a silently-defaulted "privateerproj/<name>" (the reversed Phase-B break).
		{"bare name rejected", "pvtr-github-repo", "", "", true},
		{"empty", "", "", "", true},
		{"empty namespace", "/id", "", "", true},
		{"empty id", "ns/", "", "", true},
		{"v-prefix stripped", "ossf/pvtr-github-repo@v1.4.0", "ossf/pvtr-github-repo", "1.4.0", false},
		{"v-prefix non-semver preserved", "ossf/pvtr-github-repo@vnext", "ossf/pvtr-github-repo", "vnext", false},
		// "local" is the --local install tree and "catalogs" the verified-catalog
		// cache; a hub plugin in either namespace would write into them.
		{"reserved namespace local", "local/pvtr-github-repo", "", "", true},
		{"reserved namespace catalogs", "catalogs/pvtr-github-repo", "", "", true},
		// A case-insensitive filesystem (the macOS default) maps Local/ onto local/.
		{"reserved namespace any case", "Local/pvtr-github-repo", "", "", true},
		// An "@" with no version is a pin that was not finished, not "latest".
		{"@ with no version", "ossf/pvtr-github-repo@", "", "", true},
		{"@ with only space", "ossf/pvtr-github-repo@  ", "", "", true},
		// A version is checked before the hub is asked for it.
		{"second @", "ossf/pvtr-github-repo@1.0.0@2", "", "", true},
		{"path in version", "ossf/pvtr-github-repo@1.0/../x", "", "", true},
		{"slash in version", "ossf/pvtr-github-repo@a/b", "", "", true},
		{"dot dot version", "ossf/pvtr-github-repo@..", "", "", true},
		{"leading dot version", "ossf/pvtr-github-repo@.1", "", "", true},
		{"space inside version", "ossf/pvtr-github-repo@1.0 beta", "", "", true},
		{"newline in version", "ossf/pvtr-github-repo@1.0\n2", "", "", true},
		{"version too long", "ossf/pvtr-github-repo@" + fmt.Sprintf("%0129d", 1), "", "", true},
		{"semver build metadata", "ossf/pvtr-github-repo@1.4.0+build.7", "ossf/pvtr-github-repo", "1.4.0+build.7", false},
		{"prerelease", "ossf/pvtr-github-repo@1.4.0-rc.1", "ossf/pvtr-github-repo", "1.4.0-rc.1", false},
		{"calendar version", "ossf/pvtr-github-repo@2026.12", "ossf/pvtr-github-repo", "2026.12", false},
		{"version of exactly the limit", "ossf/pvtr-github-repo@" + fmt.Sprintf("%0128d", 1), "ossf/pvtr-github-repo", fmt.Sprintf("%0128d", 1), false},
		{"v alone is a version", "ossf/pvtr-github-repo@v", "ossf/pvtr-github-repo", "v", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			namespace, pluginId, version, err := parseCoordinate(c.arg)
			if c.wantErr {
				if err == nil {
					t.Errorf("expected error for %q, got namespace=%q, pluginId=%q version=%q", c.arg, namespace, pluginId, version)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", c.arg, err)
			}
			coord := fmt.Sprintf("%s/%s", namespace, pluginId)
			if coord != c.coord || version != c.version {
				t.Errorf("parseCoordinate(%q) = (%q, %q), want (%q, %q)", c.arg, coord, version, c.coord, c.version)
			}
		})
	}
}

func TestParseCoordinate_BareNameMessageIsActionable(t *testing.T) {
	// The bare-name error must point the user at the right form.
	_, _, _, err := parseCoordinate("pvtr-github-repo")
	if err == nil {
		t.Fatal("expected error")
	}
	if got := err.Error(); !contains(got, "<namespace>/<plugin_id>") {
		t.Errorf("bare-name error should show the coordinate form, got: %q", got)
	}
}

func TestNormalizeVersion(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"v1.4.0", "1.4.0"},
		{"1.4.0", "1.4.0"},
		{"vnext", "vnext"},
		{"", ""},
		{"v", "v"},
		{"v0.1.0", "0.1.0"},
	}
	for _, c := range cases {
		if got := normalizeVersion(c.in); got != c.want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestParseCoordinate_EmptyPinMessageSaysWhatToDo(t *testing.T) {
	_, _, _, err := parseCoordinate("ossf/pvtr-github-repo@")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{`"ossf/pvtr-github-repo@"`, "no version after it", "<namespace>/<plugin_id>@<version>", "leave the @ off"} {
		if !contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

// ValidateCoordinate promises the argument is refused without a network call,
// so `install ns/id@` must fail here and not reach the hub.
func TestValidateCoordinate_EmptyPin(t *testing.T) {
	if err := ValidateCoordinate("ossf/pvtr-github-repo@"); err == nil {
		t.Error("ValidateCoordinate accepted an @ with no version")
	}
	if err := ValidateCoordinate("ossf/pvtr-github-repo"); err != nil {
		t.Errorf("ValidateCoordinate rejected a plain coordinate: %v", err)
	}
}

func TestParseCoordinate_InvalidVersionMessageSaysWhatIsAllowed(t *testing.T) {
	_, _, _, err := parseCoordinate("ossf/pvtr-github-repo@1.0/../x")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{`invalid version "1.0/../x"`, `"ossf/pvtr-github-repo@1.0/../x"`, "letters, digits and . _ + -"} {
		if !contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
