package command

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hclog "github.com/hashicorp/go-hclog"
)

func TestGeneratePlugin_RejectsIncompleteScaffoldBeforeWriting(t *testing.T) {
	const catalogPath = "data/catalogs/catalog_TEST_1_0_0.yaml"
	for _, tc := range []struct {
		name      string
		templates map[string]string
		existing  map[string]string
		wantCode  int
		wantLog   []string
	}{
		{
			name: "execution fails after emitting a prefix", wantCode: TestFail,
			templates: map[string]string{"main.go.tmpl": "package main\n{{.MissingField}}"},
			existing:  map[string]string{"main.go": "package main\n// working scanner\n"},
			wantLog:   []string{"main.go.tmpl", "executing template"},
		},
		{
			name: "parse error after an earlier valid template", wantCode: TestFail,
			templates: map[string]string{"a.go.tmpl": "package main", "z.go.tmpl": "{{if}}"},
			wantLog:   []string{"z.go.tmpl", "parsing template"},
		},
		{
			name: "static file and template produce the same filename", wantCode: TestFail,
			templates: map[string]string{"main.go": "static", "main.go.tmpl": "rendered"},
			existing:  map[string]string{"main.go": "working scanner"},
			wantLog:   []string{"main.go", "main.go.tmpl", "conflict"},
		},
		{
			name: "static and template output differ only by case", wantCode: TestFail,
			templates: map[string]string{"Main.go": "static", "main.go.tmpl": "rendered"},
			existing:  map[string]string{"main.go": "working scanner"},
			wantLog:   []string{"Main.go", "main.go.tmpl", "conflict"},
		},
		{
			name: "template output would replace a directory used by another file", wantCode: TestFail,
			templates: map[string]string{"src.tmpl": "file", "src/data.go.tmpl": "package data"},
			wantLog:   []string{"src.tmpl", "data.go.tmpl", "conflict"},
		},
		{
			name: "template collides with generated catalog", wantCode: TestFail,
			templates: map[string]string{catalogPath + ".tmpl": "template catalog"},
			existing:  map[string]string{catalogPath: "working catalog"},
			wantLog:   []string{"catalog_TEST_1_0_0.yaml.tmpl", "catalog_TEST_1_0_0.yaml", "conflict"},
		},
		{
			name: "catalog and template output differ only by case", wantCode: TestFail,
			templates: map[string]string{"data/catalogs/catalog_test_1_0_0.yaml.tmpl": "template catalog"},
			wantLog:   []string{"catalog_test_1_0_0.yaml.tmpl", "catalog_TEST_1_0_0.yaml", "conflict"},
		},
		{
			name: "output parent and file differ only by case", wantCode: TestFail,
			templates: map[string]string{"Src.tmpl": "file", "src/data.go.tmpl": "package data"},
			wantLog:   []string{"Src.tmpl", "data.go.tmpl", "conflict"},
		},
		{
			name: "template has no output filename", wantCode: TestFail,
			templates: map[string]string{"nested/.tmpl": "no filename"},
			wantLog:   []string{".tmpl", "invalid output path"},
		},
		{
			name: "template renders code that is not valid Go", wantCode: TestFail,
			templates: map[string]string{"main.go.tmpl": "package main\nfunc {"},
			existing:  map[string]string{"main.go": "package main\n// working scanner\n"},
			wantLog:   []string{"main.go", "not valid Go"},
		},
		{
			name: "existing file blocks a generated parent directory", wantCode: InternalError,
			templates: map[string]string{"a.go.tmpl": "package main", "z/file.tmpl": "nested"},
			existing:  map[string]string{"z": "existing file"},
			wantLog:   []string{"z", "directory"},
		},
		{
			name: "existing directory blocks a generated file", wantCode: InternalError,
			templates: map[string]string{"a.go.tmpl": "package main", "z.tmpl": "generated file"},
			existing:  map[string]string{"z/notes": "keep notes"},
			wantLog:   []string{"z", "regular file"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := scaffoldFixture(t, tc.templates)
			writeScaffoldFixtures(t, cfg.OutputDir, tc.existing)
			var log bytes.Buffer
			logger := hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})
			if code := generatePlugin(logger, cfg); code != tc.wantCode {
				t.Errorf("exit code = %d, want %d\n%s", code, tc.wantCode, log.String())
			}
			if got := snapshotScaffold(t, cfg.OutputDir); !maps.Equal(got, tc.existing) {
				t.Errorf("output changed after the failed generation: got %v, want %v", got, tc.existing)
			}
			if len(tc.existing) == 0 {
				if _, err := os.Stat(cfg.OutputDir); !os.IsNotExist(err) {
					t.Errorf("failed generation created an output directory: %v", err)
				}
			}
			for _, msg := range tc.wantLog {
				if !strings.Contains(log.String(), msg) {
					t.Errorf("missing %q from diagnostics:\n%s", msg, log.String())
				}
			}
		})
	}
}

func TestGeneratePlugin_RegeneratesFileWithExistingMode(t *testing.T) {
	cfg := scaffoldFixture(t, map[string]string{"main.go.tmpl": "package main\n// {{.ServiceName}}\n"})
	writeScaffoldFixtures(t, cfg.OutputDir, map[string]string{"main.go": "old", "notes.txt": "keep"})
	path := filepath.Join(cfg.OutputDir, "main.go")
	setScaffoldMode(t, path, 0o700)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if code := generatePlugin(hclog.NewNullLogger(), cfg); code != TestPass {
		t.Fatalf("generation exit code = %d", code)
	}
	after, err := os.Stat(path)
	if err != nil || after.Mode().Perm() != before.Mode().Perm() {
		t.Errorf("mode changed after regeneration: before %v, after %v (%v)", before, after, err)
	}
	files := snapshotScaffold(t, cfg.OutputDir)
	if files["main.go"] != "package main\n// test-svc\n" || files["notes.txt"] != "keep" {
		t.Errorf("unexpected scaffold contents: %v", files)
	}
	assertNoScaffoldStaging(t, cfg.OutputDir)
}

func TestGeneratePlugin_RefusesSourceAndDestinationLinks(t *testing.T) {
	for _, linkIn := range []string{"source", "destination"} {
		t.Run(linkIn, func(t *testing.T) {
			cfg := scaffoldFixture(t, map[string]string{"a.go.tmpl": "package a", "z.go.tmpl": "package z"})
			var link string
			wantCode := InternalError
			wantLog := "regular file"
			if linkIn == "source" {
				link = filepath.Join(cfg.TemplatesDir, "z-link.tmpl")
				wantLog = "symbolic link"
			} else {
				writeScaffoldFixtures(t, cfg.OutputDir, map[string]string{"a.go": "old"})
				link = filepath.Join(cfg.OutputDir, "z.go")
			}
			target := filepath.Join(t.TempDir(), "target.txt")
			if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("creating symlink: %v", err)
			}
			assertScaffoldFailure(t, cfg, wantCode, wantLog)
			if got, err := os.Readlink(link); err != nil || got != target {
				t.Errorf("link changed: %q (%v)", got, err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
				t.Errorf("link target changed: %q (%v)", got, err)
			}
			if linkIn == "destination" {
				if files := snapshotScaffold(t, cfg.OutputDir); !maps.Equal(files, map[string]string{"a.go": "old", "z.go": "original"}) {
					t.Errorf("scaffold changed: %v", files)
				}
				assertNoScaffoldStaging(t, cfg.OutputDir)
			} else if _, err := os.Stat(cfg.OutputDir); !os.IsNotExist(err) {
				t.Errorf("generator with a symlinked input created output: %v", err)
			}
		})
	}
}

func TestGeneratePlugin_ReadOnlyPathsLeaveOutputIntact(t *testing.T) {
	for _, readOnly := range []string{"file", "directory"} {
		t.Run(readOnly, func(t *testing.T) {
			cfg := scaffoldFixture(t, map[string]string{"a.tmpl": "new a", "z/out.tmpl": "new z"})
			original := map[string]string{"a": "old a", "z/out": "old z"}
			writeScaffoldFixtures(t, cfg.OutputDir, original)
			parent := filepath.Join(cfg.OutputDir, "z")
			destination := filepath.Join(parent, "out")
			if readOnly == "file" {
				setScaffoldMode(t, destination, 0o444)
				f, err := os.OpenFile(destination, os.O_WRONLY, 0)
				if err == nil {
					_ = f.Close()
					t.Skip("current user can open a read-only file for writing")
				}
				if !errors.Is(err, fs.ErrPermission) {
					t.Fatal(err)
				}
				assertScaffoldFailure(t, cfg, InternalError, "checking write access")
			} else {
				setScaffoldMode(t, parent, 0o555)
				tmp, err := os.MkdirTemp(parent, "probe-")
				if err == nil {
					_ = os.Remove(tmp)
					t.Skip("current user can create files in a read-only directory")
				}
				if !errors.Is(err, fs.ErrPermission) {
					t.Fatal(err)
				}
				assertScaffoldFailure(t, cfg, InternalError, "staging output file")
			}
			if got := snapshotScaffold(t, cfg.OutputDir); !maps.Equal(got, original) {
				t.Errorf("scaffold changed: got %v, want %v", got, original)
			}
			assertNoScaffoldStaging(t, cfg.OutputDir)
		})
	}
}

func TestStageScaffold_CleansCreatedDirectoriesOnFailure(t *testing.T) {
	root := t.TempDir()
	writeScaffoldFixtures(t, root, map[string]string{"blocked": "keep"})
	files := []scaffoldFile{
		{name: filepath.Join("created", "nested", "first"), data: []byte("first"), mode: 0o644},
		{name: filepath.Join("blocked", "second"), data: []byte("second"), mode: 0o644},
	}
	if staged, err := stageScaffold(root, files); err == nil {
		staged.cleanup()
		t.Fatal("expected staging to fail")
	}
	if _, err := os.Stat(filepath.Join(root, "created")); !os.IsNotExist(err) {
		t.Errorf("empty directory left behind after staging failed: %v", err)
	}
	assertNoScaffoldStaging(t, root)
}

func TestStagedScaffold_ReportsPublishedFilesOnRenameFailure(t *testing.T) {
	root := t.TempDir()
	writeScaffoldFixtures(t, root, map[string]string{"a": "old a", "c": "old c"})
	files := []scaffoldFile{
		{name: "a", data: []byte("new a"), mode: 0o644},
		{name: "b", data: []byte("new b"), mode: 0o644},
		{name: "c", data: []byte("new c"), mode: 0o644},
	}
	staged, err := stageScaffold(root, files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(staged.cleanup)
	if err := os.Mkdir(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = staged.publish()
	if err == nil || !strings.Contains(err.Error(), `files already published: ["a"]`) {
		t.Errorf("rename failure omitted published paths: %v", err)
	}
	staged.cleanup()
	if got := snapshotScaffold(t, root); !maps.Equal(got, map[string]string{"a": "new a", "c": "old c"}) {
		t.Errorf("unexpected files after publishing stopped: %v", got)
	}
	assertNoScaffoldStaging(t, root)
}

func assertScaffoldFailure(t *testing.T, cfg PluginConfig, wantCode int, wantLog string) {
	t.Helper()
	var log bytes.Buffer
	logger := hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})
	if code := generatePlugin(logger, cfg); code != wantCode || !strings.Contains(log.String(), wantLog) {
		t.Errorf("exit code = %d, want %d and diagnostic %q\n%s", code, wantCode, wantLog, log.String())
	}
}

func setScaffoldMode(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, info.Mode().Perm()) })
}

func assertNoScaffoldStaging(t *testing.T, root string) {
	t.Helper()
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(entry.Name(), ".pvtr-generate-") {
			t.Errorf("temporary staging path left behind: %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func scaffoldFixture(t *testing.T, templates map[string]string) PluginConfig {
	t.Helper()
	cfg := PluginConfig{
		TemplatesDir: t.TempDir(), SourcePath: writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST"),
		OutputDir: filepath.Join(t.TempDir(), "plugin"), ServiceName: "test-svc", Organization: "test-org",
	}
	writeScaffoldFixtures(t, cfg.TemplatesDir, templates)
	return cfg
}

func writeScaffoldFixtures(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshotScaffold(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return files
	}
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err == nil {
			files[path] = string(content)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
