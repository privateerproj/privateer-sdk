package waiver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSave_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFile)
	// Values YAML would read as something else if they were not quoted.
	odd := valid()
	odd.ID, odd.Target, odd.Control = "W-2", AnyTarget, "2027-01-01"
	odd.Reason = "yes: \"quoted\" # not a comment\nsecond line"
	odd.Owner = "@alice"
	file := New()
	file.Waivers = []Waiver{valid(), odd}

	if err := file.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !reflect.DeepEqual(loaded, file) {
		t.Errorf("loaded %+v, want %+v", loaded, file)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(data), "# Accepted findings.") {
		t.Errorf("the header is missing: %q, %v", data, err)
	}
}

func TestSave_SetsTheVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFile)
	if err := (File{}).Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if file, err := Load(path); err != nil || file.Version != 1 {
		t.Errorf("Load = %+v, %v", file, err)
	}
}

// A file that cannot be read back is never written over a good one.
func TestSave_RefusesAnInvalidFile(t *testing.T) {
	path := writeFile(t, "version: 1\nwaivers: []\n")
	file := New()
	file.Waivers = []Waiver{{ID: "W-1"}}

	if err := file.Save(path); err == nil || !strings.Contains(err.Error(), "not saving") {
		t.Fatalf("err = %v, want a refusal", err)
	}

	if data, _ := os.ReadFile(path); string(data) != "version: 1\nwaivers: []\n" {
		t.Errorf("the file was changed: %q", data)
	}
}

func TestSave_MissingDirectory(t *testing.T) {
	err := New().Save(filepath.Join(t.TempDir(), "none", DefaultFile))
	if err == nil || !strings.Contains(err.Error(), "writing") {
		t.Errorf("err = %v", err)
	}
}
