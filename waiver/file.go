package waiver

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/goccy/go-yaml"
)

// DefaultFile is the waiver file's name, kept beside the config so that the two
// are reviewed together.
const DefaultFile = "waivers.yml"

// fileVersion is the file format this package reads and writes.
const fileVersion = 1

// File is the content of a waiver file.
type File struct {
	Version int      `yaml:"version" json:"version"`
	Waivers []Waiver `yaml:"waivers" json:"waivers"`
}

// New returns an empty file in the current format.
func New() File { return File{Version: fileVersion, Waivers: []Waiver{}} }

// Load reads and checks the waiver file at path. An unknown key, a wrong
// version or an invalid entry fails the whole file, and every problem is
// reported: a gate must not run on a list that was only half read. A file that
// does not exist is an error wrapping fs.ErrNotExist.
func Load(path string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return New(), fmt.Errorf("reading waivers: %w", err)
	}
	file, err := parse(data)
	if err != nil {
		return New(), fmt.Errorf("%s: %w", path, err)
	}
	return file, nil
}

// LoadOptional is Load, except that a missing file holds no waivers.
func LoadOptional(path string) (File, error) {
	file, err := Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return New(), nil
	}
	return file, err
}

func parse(data []byte) (File, error) {
	file := New()
	if len(bytes.TrimSpace(data)) == 0 {
		return file, nil
	}
	// A misspelled key, such as "expire", would otherwise be silently ignored.
	if err := yaml.UnmarshalWithOptions(data, &file, yaml.DisallowUnknownField()); err != nil {
		return file, fmt.Errorf("parsing: %w", err)
	}
	if file.Version != fileVersion {
		return file, fmt.Errorf("version %d is not supported; this reads version %d", file.Version, fileVersion)
	}
	if file.Waivers == nil {
		file.Waivers = []Waiver{}
	}
	return file, file.Validate()
}

// Validate reports every invalid waiver and every ID used twice.
func (f File) Validate() error {
	var problems []error
	seen := map[string]bool{}
	for i, w := range f.Waivers {
		if err := w.Validate(); err != nil {
			problems = append(problems, fmt.Errorf("waiver %d (%q): %w", i+1, w.ID, err))
		}
		if w.ID != "" && seen[w.ID] {
			problems = append(problems, fmt.Errorf("id %q is used twice", w.ID))
		}
		seen[w.ID] = true
	}
	return errors.Join(problems...)
}
