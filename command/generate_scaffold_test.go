package command

import (
	"bytes"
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
			name: "template has no output filename", wantCode: TestFail,
			templates: map[string]string{"nested/.tmpl": "no filename"},
			wantLog:   []string{".tmpl", "invalid output path"},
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
