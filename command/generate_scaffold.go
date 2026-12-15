package command

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/gemaraproj/go-gemara"
	"github.com/privateerproj/privateer-sdk/utils"
	"gopkg.in/yaml.v3"
)

type scaffoldFile struct {
	source   string // empty for the generated catalog
	name     string // relative to the output directory
	data     []byte
	mode     fs.FileMode
	keepMode bool // the output already exists, so replacement preserves its mode
}

func (f scaffoldFile) origin() string {
	if f.source == "" {
		return "generated catalog"
	}
	return f.source
}

func planScaffold(templatesDir string, catalog *gemara.ControlCatalog) ([]scaffoldFile, error) {
	var files []scaffoldFile
	err := filepath.WalkDir(templatesDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("template input %s is a symbolic link", path)
		}
		rel, err := filepath.Rel(templatesDir, path)
		if err != nil {
			return err
		}
		files = append(files, scaffoldFile{source: path, name: strings.TrimSuffix(rel, ".tmpl")})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking templates directory: %w", err)
	}
	id := snakeCase(catalog.Metadata.Id)
	version := snakeCase(catalog.Metadata.Version)
	catalogName := fmt.Sprintf("catalog_%s_%s.yaml", id, version)
	return append(files, scaffoldFile{name: filepath.Join("data", "catalogs", catalogName)}), nil
}

// checkScaffoldPaths reviews all planned paths before rendering or publishing.
// A file may conflict with another file or with any directory leading to one.
func checkScaffoldPaths(files []scaffoldFile) error {
	byName := make(map[string]scaffoldFile, len(files))
	for _, file := range files {
		if !filepath.IsLocal(file.name) || filepath.Clean(file.name) == "." || filepath.Base(file.source) == ".tmpl" {
			return fmt.Errorf("invalid output path %q from %s", file.name, file.origin())
		}
		key := scaffoldPathKey(file.name)
		if previous, exists := byName[key]; exists {
			return fmt.Errorf("output path conflict for %q between %s and %s", file.name, previous.origin(), file.origin())
		}
		byName[key] = file
	}
	for _, file := range files {
		for dir := filepath.Dir(file.name); dir != "."; dir = filepath.Dir(dir) {
			if parent, exists := byName[scaffoldPathKey(dir)]; exists {
				return fmt.Errorf("output path conflict: %s generates file %q, which %s needs as a directory", parent.origin(), dir, file.origin())
			}
		}
	}
	return nil
}

func scaffoldPathKey(path string) string {
	// Generated scaffolds can be used on case-insensitive volumes regardless
	// of the platform that created them.
	return strings.ToLower(filepath.Clean(path))
}

func renderScaffoldFile(file *scaffoldFile, data CatalogData) error {
	var rendered bytes.Buffer
	if file.source == "" {
		encoder := yaml.NewEncoder(&rendered)
		encoder.SetIndent(2)
		if err := encoder.Encode(&data.ControlCatalog); err != nil {
			return fmt.Errorf("encoding generated catalog %s: %w", file.name, err)
		}
		file.data, file.mode = rendered.Bytes(), 0o644
		return nil
	}
	content, err := os.ReadFile(file.source)
	if err != nil {
		return fmt.Errorf("reading template input %s: %w", file.source, err)
	}
	if filepath.Ext(file.source) != ".tmpl" {
		replaced := strings.ReplaceAll(string(content), "__SERVICE_NAME__", data.ServiceName)
		file.data = []byte(strings.ReplaceAll(replaced, "__ORGANIZATION__", data.Organization))
		file.mode = 0o644
		if info, err := os.Stat(file.source); err == nil {
			file.mode = info.Mode().Perm()
		}
		return nil
	}
	tmpl, err := template.New("plugin").Funcs(template.FuncMap{
		"as_text": func(in string) string { return strings.TrimSpace(strings.ReplaceAll(in, "\n", " ")) },
		"default": func(in string, out string) string {
			if in != "" {
				return in
			}
			return out
		},
		"snake_case": snakeCase,
	}).Parse(string(content))
	if err != nil {
		return fmt.Errorf("parsing template %s: %w", file.source, err)
	}
	if err := tmpl.Execute(&rendered, data); err != nil {
		return fmt.Errorf("executing template %s for %s: %w", file.source, file.name, err)
	}
	file.data, file.mode = rendered.Bytes(), 0o666
	return nil
}

// checkGeneratedGo parses each Go file of the rendered scaffold, so a catalog
// or template that renders code that is not valid Go fails generation instead
// of writing a plugin that does not compile.
func checkGeneratedGo(files []scaffoldFile) error {
	var errs []error
	for _, file := range files {
		if filepath.Ext(file.name) != ".go" {
			continue
		}
		if _, err := parser.ParseFile(token.NewFileSet(), file.name, file.data, parser.AllErrors); err != nil {
			errs = append(errs, fmt.Errorf("generated %s from %s is not valid Go: %w", file.name, file.origin(), err))
		}
	}
	return errors.Join(errs...)
}

// checkScaffoldDestination finds filesystem conflicts before any file is
// published. Existing regular files can be regenerated when writable.
func checkScaffoldDestination(root string, files []scaffoldFile) error {
	if root == "" {
		return errors.New("output directory is empty")
	}
	if err := checkScaffoldDir(root); err != nil {
		return err
	}
	checked := map[string]bool{".": true}
	for i := range files {
		file := &files[i]
		for dir := filepath.Dir(file.name); !checked[dir]; dir = filepath.Dir(dir) {
			if err := checkScaffoldDir(filepath.Join(root, dir)); err != nil {
				return err
			}
			checked[dir] = true
		}
		path := filepath.Join(root, file.name)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("checking output file %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("output path %s must be a regular file", path)
		}
		out, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("checking write access to %s: %w", path, err)
		}
		if err := out.Close(); err != nil {
			return fmt.Errorf("closing output file %s: %w", path, err)
		}
		file.mode = info.Mode().Perm()
		file.keepMode = true
	}
	return nil
}

func checkScaffoldDir(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking output directory %s: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("output path %s must be a directory", path)
	}
	return nil
}

type stagedScaffoldFile struct {
	name string
	temp string
	dest string
}

type stagedScaffold struct {
	files       []stagedScaffoldFile
	stageDirs   map[string]string
	createdDirs []string
}

func writeScaffold(root string, files []scaffoldFile) error {
	staged, err := stageScaffold(root, files)
	if err != nil {
		return err
	}
	defer staged.cleanup()
	return staged.publish()
}

// stageScaffold writes every file before any rename into a final path. A
// staging failure leaves destination files untouched.
func stageScaffold(root string, files []scaffoldFile) (*stagedScaffold, error) {
	staged := &stagedScaffold{stageDirs: make(map[string]string)}
	for _, file := range files {
		if err := staged.add(root, file); err != nil {
			staged.cleanup()
			return nil, err
		}
	}
	return staged, nil
}

// utils.WriteFileAtomic writes and publishes in one call and sets an exact
// mode. Here all writes must finish before publication begins. OpenFile in a
// private staging directory also applies the caller's umask to new files.
func (s *stagedScaffold) add(root string, file scaffoldFile) error {
	dest := filepath.Join(root, file.name)
	dir := filepath.Dir(dest)
	stage := s.stageDirs[dir]
	if stage == "" {
		if err := s.ensureDir(dir); err != nil {
			return fmt.Errorf("creating output directory for %s: %w", dest, err)
		}
		var err error
		stage, err = os.MkdirTemp(dir, ".pvtr-generate-")
		if err != nil {
			return fmt.Errorf("staging output file %s: %w", dest, err)
		}
		s.stageDirs[dir] = stage
	}
	tmp := filepath.Join(stage, filepath.Base(dest))
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, file.mode)
	if err != nil {
		return fmt.Errorf("staging output file %s: %w", dest, err)
	}
	_, writeErr := out.Write(file.data)
	var modeErr error
	if file.keepMode {
		modeErr = out.Chmod(file.mode)
	}
	if err := errors.Join(writeErr, modeErr, out.Close()); err != nil {
		return fmt.Errorf("writing staged output file %s: %w", dest, err)
	}
	s.files = append(s.files, stagedScaffoldFile{name: file.name, temp: tmp, dest: dest})
	return nil
}

func (s *stagedScaffold) ensureDir(dir string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory", dir)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return err
	}
	if err := s.ensureDir(parent); err != nil {
		return err
	}
	if err := os.Mkdir(dir, utils.DirPermissions); err != nil {
		if errors.Is(err, fs.ErrExist) {
			info, statErr := os.Stat(dir)
			if statErr == nil && info.IsDir() {
				return nil
			}
		}
		return err
	}
	s.createdDirs = append(s.createdDirs, dir)
	return nil
}

func (s *stagedScaffold) publish() error {
	published := make([]string, 0, len(s.files))
	for _, file := range s.files {
		if err := os.Rename(file.temp, file.dest); err != nil {
			return fmt.Errorf("publishing output file %s (files already published: %q): %w", file.dest, published, err)
		}
		published = append(published, file.name)
	}
	return nil
}

func (s *stagedScaffold) cleanup() {
	for _, dir := range s.stageDirs {
		_ = os.RemoveAll(dir)
	}
	// Remove only directories this attempt created and left empty.
	for i := len(s.createdDirs) - 1; i >= 0; i-- {
		_ = os.Remove(s.createdDirs[i])
	}
}
