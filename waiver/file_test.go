package waiver

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), DefaultFile)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	file, err := Load(writeFile(t, `
version: 1
waivers:
  - id: W-1
    target: repo
    catalog: osps
    control: C1
    requirement: C1.1
    reason: tracked in issue 12
    owner: "@alice"
    created: 2026-12-15
    expires: 2027-01-31
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Waiver{ID: "W-1", Target: "repo", Catalog: "osps", Control: "C1", Requirement: "C1.1",
		Reason: "tracked in issue 12", Owner: "@alice", Created: "2026-12-15", Expires: "2027-01-31"}
	if len(file.Waivers) != 1 || file.Waivers[0] != want {
		t.Errorf("waivers = %+v, want %+v", file.Waivers, want)
	}
}

func TestLoad_Refusals(t *testing.T) {
	const entry = "  - {id: W-1, target: repo, control: C1, reason: r, expires: 2027-01-31}\n"
	for name, tc := range map[string]struct{ content, want string }{
		"not YAML":          {"version: [", "parsing"},
		"a misspelled key":  {"version: 1\nwaivers:\n  - {id: W-1, target: repo, control: C1, reason: r, expire: 2027-01-31}\n", "expire"},
		"an unknown key":    {"version: 1\nwaiver: []\n", "waiver"},
		"another version":   {"version: 2\nwaivers: []\n", "version 2 is not supported"},
		"an invalid entry":  {"version: 1\nwaivers:\n  - {id: W-1}\n", "target is required"},
		"an id used twice":  {"version: 1\nwaivers:\n" + entry + entry, "used twice"},
		"an unreadable day": {"version: 1\nwaivers:\n  - {id: W-1, target: repo, control: C1, reason: r, expires: soon}\n", "not a date"},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := Load(writeFile(t, tc.content))

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if len(file.Waivers) != 0 {
				t.Errorf("a refused file still yielded %d waivers", len(file.Waivers))
			}
		})
	}
}

func TestLoad_Empty(t *testing.T) {
	for name, content := range map[string]string{"nothing": "", "blank": "\n\n", "version only": "version: 1\n"} {
		file, err := Load(writeFile(t, content))
		if err != nil || file.Version != 1 || file.Waivers == nil || len(file.Waivers) != 0 {
			t.Errorf("%s: got %+v, %v", name, file, err)
		}
	}
}

// A missing file is only no waivers when the caller did not ask for it by name.
func TestLoad_Missing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.yml")
	if _, err := Load(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load: err = %v, want fs.ErrNotExist", err)
	}
	file, err := LoadOptional(path)
	if err != nil || len(file.Waivers) != 0 {
		t.Errorf("LoadOptional = %+v, %v", file, err)
	}
	if _, err := LoadOptional(writeFile(t, "version: 9\n")); err == nil {
		t.Error("LoadOptional must still refuse a bad file")
	}
}
