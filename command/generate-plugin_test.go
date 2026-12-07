package command

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
)

func TestResolveSourcePath(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expected    string
		unixOnly    bool
		windowsOnly bool
	}{
		{
			name:     "unix absolute path preserved",
			input:    "/path/to/catalog.yaml",
			expected: "/path/to/catalog.yaml",
			unixOnly: true,
		},
		{
			name:        "windows drive path preserved",
			input:       `C:\path\to\catalog.yaml`,
			expected:    `C:\path\to\catalog.yaml`,
			windowsOnly: true,
		},
		{
			name:        "windows drive path with literal percent preserved",
			input:       `C:\path\to\catalog%20source.yaml`,
			expected:    `C:\path\to\catalog%20source.yaml`,
			windowsOnly: true,
		},
		{
			name:        "windows UNC path preserved",
			input:       `\\server\share\catalog.yaml`,
			expected:    `\\server\share\catalog.yaml`,
			windowsOnly: true,
		},
		{
			name:     "https URL passed through",
			input:    "https://example.com/catalog.yaml",
			expected: "https://example.com/catalog.yaml",
		},
		{
			name:     "https URL with query and fragment passed through",
			input:    "https://example.com/catalog.yaml?ref=main&raw=1#section",
			expected: "https://example.com/catalog.yaml?ref=main&raw=1#section",
		},
		{
			name:     "file:// URL passed through",
			input:    "file:///path/to/catalog.yaml",
			expected: "file:///path/to/catalog.yaml",
		},
		{
			name:     "encoded file:// URL passed through without double-encoding",
			input:    "file:///path/to/catalog%2520source.yaml",
			expected: "file:///path/to/catalog%2520source.yaml",
		},
		{
			name:     "http URL passed through for fetcher to handle",
			input:    "http://example.com/catalog.yaml",
			expected: "http://example.com/catalog.yaml",
		},
		{
			name:     "other schemes passed through for fetcher to handle",
			input:    "ftp://example.com/catalog.yaml",
			expected: "ftp://example.com/catalog.yaml",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unixOnly && runtime.GOOS == "windows" {
				t.Skip("input is a Unix-absolute path; not meaningful on Windows")
			}
			if tc.windowsOnly && runtime.GOOS != "windows" {
				t.Skip("input is a Windows path; not meaningful on non-Windows")
			}
			result, err := resolveSourcePath(tc.input)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if result != tc.expected {
				t.Errorf("expected %s, got %s", tc.expected, result)
			}
		})
	}
}

// TestResolveSourcePathRelative verifies relative paths are resolved against
// the current working directory as OS-native absolute paths without percent
// encoding or URI wrapping.
func TestResolveSourcePathRelative(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	for _, name := range []string{
		"catalog.yaml",
		"catalog source.yaml",
		"catalog%20source.yaml",
		"catalog%.yaml",
		"catalog%2520source.yaml",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := resolveSourcePath(name)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			want := filepath.Join(tmp, name)
			if got != want {
				t.Errorf("expected %q, got %q", want, got)
			}
		})
	}
}

func TestCopyNonTemplateFile(t *testing.T) {
	tests := []struct {
		name            string
		inputContent    string
		serviceName     string
		organization    string
		expectedContent string
	}{
		{
			name:            "replaces SERVICE_NAME and ORGANIZATION placeholders",
			inputContent:    "name: __SERVICE_NAME__\norg: __ORGANIZATION__\n",
			serviceName:     "my-plugin",
			organization:    "my-org",
			expectedContent: "name: my-plugin\norg: my-org\n",
		},
		{
			name:            "no placeholders passes through unchanged",
			inputContent:    "version: 2\nbefore:\n  hooks:\n    - go mod tidy\n",
			serviceName:     "my-plugin",
			organization:    "my-org",
			expectedContent: "version: 2\nbefore:\n  hooks:\n    - go mod tidy\n",
		},
		{
			name:            "multiple occurrences of same placeholder all replaced",
			inputContent:    "a: __SERVICE_NAME__\nb: __SERVICE_NAME__\nc: __ORGANIZATION__\nd: __ORGANIZATION__\n",
			serviceName:     "svc",
			organization:    "org",
			expectedContent: "a: svc\nb: svc\nc: org\nd: org\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srcDir := t.TempDir()
			outDir := t.TempDir()

			srcPath := filepath.Join(srcDir, "testfile.yaml")
			if err := os.WriteFile(srcPath, []byte(tc.inputContent), 0644); err != nil {
				t.Fatalf("failed to write source file: %v", err)
			}

			data := CatalogData{
				ServiceName:  tc.serviceName,
				Organization: tc.organization,
			}

			err := copyNonTemplateFile(data, srcPath, "testfile.yaml", outDir)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got, err := os.ReadFile(filepath.Join(outDir, "testfile.yaml"))
			if err != nil {
				t.Fatalf("failed to read output file: %v", err)
			}

			if string(got) != tc.expectedContent {
				t.Errorf("expected %q, got %q", tc.expectedContent, string(got))
			}
		})
	}
}

func TestCopyNonTemplateFilePreservesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file permission bits (0755) are not modeled on Windows")
	}
	srcDir := t.TempDir()
	outDir := t.TempDir()

	srcPath := filepath.Join(srcDir, "script.sh")
	if err := os.WriteFile(srcPath, []byte("#!/bin/bash\n"), 0755); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	data := CatalogData{ServiceName: "svc", Organization: "org"}
	err := copyNonTemplateFile(data, srcPath, "script.sh", outDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	fi, err := os.Stat(filepath.Join(outDir, "script.sh"))
	if err != nil {
		t.Fatalf("failed to stat output file: %v", err)
	}

	if fi.Mode().Perm() != 0755 {
		t.Errorf("expected mode 0755, got %o", fi.Mode().Perm())
	}
}

func TestCopyNonTemplateFileMissingSource(t *testing.T) {
	outDir := t.TempDir()

	data := CatalogData{ServiceName: "svc", Organization: "org"}
	err := copyNonTemplateFile(data, "/nonexistent/file.yaml", "file.yaml", outDir)
	if err == nil {
		t.Fatal("expected error for missing source file, got nil")
	}
}

// TestGeneratePlugin_BadUsage verifies that each missing required flag
// produces the BadUsage exit code (4), matching the contract used by `pvtr run`.
func TestGeneratePlugin_BadUsage(t *testing.T) {
	tests := []struct {
		name         string
		sourcePath   string
		serviceName  string
		organization string
	}{
		{
			name: "missing source-path",
		},
		{
			name:       "missing service-name",
			sourcePath: "any.yaml",
		},
		{
			name:        "missing organization",
			sourcePath:  "any.yaml",
			serviceName: "svc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)

			if tc.sourcePath != "" {
				viper.Set("source-path", tc.sourcePath)
			}
			if tc.serviceName != "" {
				viper.Set("service-name", tc.serviceName)
			}
			if tc.organization != "" {
				viper.Set("organization", tc.organization)
			}
			viper.Set("local-templates", t.TempDir())
			viper.Set("output-dir", t.TempDir())

			got := GeneratePlugin(hclog.NewNullLogger())
			if got != BadUsage {
				t.Errorf("expected BadUsage (%d), got %d", BadUsage, got)
			}
		})
	}
}

func TestUpdateGeneratedPluginDependencies(t *testing.T) {
	origExecCommand := execCommand
	t.Cleanup(func() { execCommand = origExecCommand })

	t.Run("skips when go.mod does not exist", func(t *testing.T) {
		called := false
		execCommand = func(dir string, name string, args ...string) error {
			called = true
			return nil
		}

		tmpDir := t.TempDir()
		err := updateGeneratedPluginDependencies(tmpDir, hclog.NewNullLogger())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if called {
			t.Error("expected execCommand not to be called when go.mod is absent")
		}
	})

	t.Run("runs go get and go mod tidy when go.mod exists", func(t *testing.T) {
		var invocations [][]string
		execCommand = func(dir string, name string, args ...string) error {
			invocations = append(invocations, append([]string{name}, args...))
			return nil
		}

		tmpDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module test\n"), 0644); err != nil {
			t.Fatalf("failed to create go.mod: %v", err)
		}

		err := updateGeneratedPluginDependencies(tmpDir, hclog.NewNullLogger())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(invocations) != 2 {
			t.Fatalf("expected 2 command invocations, got %d", len(invocations))
		}

		expectedGet := []string{"go", "get", "github.com/privateerproj/privateer-sdk@latest"}
		if strings.Join(invocations[0], " ") != strings.Join(expectedGet, " ") {
			t.Errorf("expected first command %v, got %v", expectedGet, invocations[0])
		}

		expectedTidy := []string{"go", "mod", "tidy"}
		if strings.Join(invocations[1], " ") != strings.Join(expectedTidy, " ") {
			t.Errorf("expected second command %v, got %v", expectedTidy, invocations[1])
		}
	})

	errorTests := []struct {
		name       string
		failArg    string
		wantErrSub string
	}{
		{
			name:       "returns error when go get fails",
			failArg:    "get",
			wantErrSub: "failed to get latest privateer-sdk",
		},
		{
			name:       "returns error when go mod tidy fails",
			failArg:    "mod",
			wantErrSub: "failed to tidy go.mod",
		},
	}

	for _, tt := range errorTests {
		t.Run(tt.name, func(t *testing.T) {
			execCommand = func(dir string, name string, args ...string) error {
				if len(args) > 0 && args[0] == tt.failArg {
					return errors.New("command execution failed")
				}
				return nil
			}

			tmpDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module test\n"), 0644); err != nil {
				t.Fatalf("failed to create go.mod: %v", err)
			}

			err := updateGeneratedPluginDependencies(tmpDir, hclog.NewNullLogger())
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErrSub) {
				t.Errorf("expected error message to mention %q, got: %v", tt.wantErrSub, err)
			}
		})
	}
}

func writeTestCatalog(t *testing.T, dir, filename, id string) string {
	t.Helper()
	content := "metadata:\n" +
		"  id: " + id + "\n" +
		"  version: 1.0.0\n" +
		"  description: test catalog\n" +
		"  author:\n" +
		"    id: test\n" +
		"    name: Test\n" +
		"    type: Human\n" +
		"title: Test Catalog " + id + "\n" +
		"families:\n" +
		"  - id: fam1\n" +
		"    title: Family 1\n" +
		"    description: test family\n" +
		"controls:\n" +
		"  - id: CTRL-1\n" +
		"    family: fam1\n" +
		"    title: Control 1\n" +
		"    objective: test objective\n" +
		"    assessment-requirements:\n" +
		"      - id: REQ-1\n" +
		"        text: test requirement\n"
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write catalog %s: %v", path, err)
	}
	return path
}

func TestGeneratePlugin_SourcePathLiteralPercent(t *testing.T) {
	runGen := func(t *testing.T, sourcePath string) (int, string) {
		t.Helper()
		templatesDir := t.TempDir()
		tmplPath := filepath.Join(templatesDir, "id.txt.tmpl")
		if err := os.WriteFile(tmplPath, []byte("{{.Metadata.Id}}"), 0644); err != nil {
			t.Fatalf("failed to write template: %v", err)
		}
		outDir := t.TempDir()
		cfg := PluginConfig{
			TemplatesDir: templatesDir,
			SourcePath:   sourcePath,
			OutputDir:    outDir,
			ServiceName:  "test-svc",
			Organization: "test-org",
		}
		code := generatePlugin(hclog.NewNullLogger(), cfg)
		got, _ := os.ReadFile(filepath.Join(outDir, "id.txt"))
		return code, string(got)
	}

	t.Run("relative literal %20 selects INTENDED over DIFFERENT", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog%20source.yaml", "INTENDED")
		writeTestCatalog(t, tmp, "catalog source.yaml", "DIFFERENT")
		t.Chdir(tmp)

		templatesDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(templatesDir, "id.txt.tmpl"), []byte("{{.Metadata.Id}}"), 0644); err != nil {
			t.Fatalf("failed to write template: %v", err)
		}
		outDir := t.TempDir()
		code := generatePlugin(hclog.NewNullLogger(), PluginConfig{
			TemplatesDir: templatesDir,
			SourcePath:   "catalog%20source.yaml",
			OutputDir:    outDir,
			ServiceName:  "test-svc",
			Organization: "test-org",
		})
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		got, err := os.ReadFile(filepath.Join(outDir, "id.txt"))
		if err != nil {
			t.Fatalf("failed to read rendered output: %v", err)
		}
		if string(got) != "INTENDED" {
			t.Errorf("expected rendered ID %q, got %q", "INTENDED", string(got))
		}
		writtenCatalog, err := os.ReadFile(filepath.Join(outDir, "data", "catalogs", "catalog_intended_1_0_0.yaml"))
		if err != nil {
			t.Fatalf("expected generated catalog for INTENDED, got error: %v", err)
		}
		if !strings.Contains(string(writtenCatalog), "id: INTENDED") {
			t.Errorf("expected generated catalog to contain INTENDED, got:\n%s", string(writtenCatalog))
		}
	})

	t.Run("absolute literal %20 selects INTENDED over DIFFERENT", func(t *testing.T) {
		tmp := t.TempDir()
		intendedPath := writeTestCatalog(t, tmp, "catalog%20source.yaml", "INTENDED")
		writeTestCatalog(t, tmp, "catalog source.yaml", "DIFFERENT")

		code, got := runGen(t, intendedPath)
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "INTENDED" {
			t.Errorf("expected rendered ID %q, got %q", "INTENDED", got)
		}
	})

	t.Run("relative literal %20 when decoded counterpart absent", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog%20source.yaml", "INTENDED")
		t.Chdir(tmp)

		code, got := runGen(t, "catalog%20source.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "INTENDED" {
			t.Errorf("expected rendered ID %q, got %q", "INTENDED", got)
		}
	})

	t.Run("relative bare percent in filename", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog%.yaml", "BARE_PERCENT")
		t.Chdir(tmp)

		code, got := runGen(t, "catalog%.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "BARE_PERCENT" {
			t.Errorf("expected rendered ID %q, got %q", "BARE_PERCENT", got)
		}
	})

	t.Run("absolute bare percent in filename", func(t *testing.T) {
		tmp := t.TempDir()
		p := writeTestCatalog(t, tmp, "catalog%.yaml", "BARE_PERCENT")

		code, got := runGen(t, p)
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "BARE_PERCENT" {
			t.Errorf("expected rendered ID %q, got %q", "BARE_PERCENT", got)
		}
	})

	t.Run("relative literal %2520 not double-decoded", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog%2520source.yaml", "DOUBLE_ESCAPED")
		writeTestCatalog(t, tmp, "catalog%20source.yaml", "SINGLE_ESCAPED")
		t.Chdir(tmp)

		code, got := runGen(t, "catalog%2520source.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "DOUBLE_ESCAPED" {
			t.Errorf("expected rendered ID %q, got %q", "DOUBLE_ESCAPED", got)
		}
	})

	t.Run("relative filename with space", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog source.yaml", "WITH_SPACE")
		t.Chdir(tmp)

		code, got := runGen(t, "catalog source.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "WITH_SPACE" {
			t.Errorf("expected rendered ID %q, got %q", "WITH_SPACE", got)
		}
	})

	t.Run("explicit encoded file URI selects space filename", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog source.yaml", "SPACE_VIA_URI")
		writeTestCatalog(t, tmp, "catalog%20source.yaml", "LITERAL_PERCENT")
		t.Chdir(tmp)

		code, got := runGen(t, "file://./catalog%20source.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "SPACE_VIA_URI" {
			t.Errorf("expected rendered ID %q, got %q", "SPACE_VIA_URI", got)
		}
	})

	t.Run("explicit file URI with %2520 selects literal %20 filename", func(t *testing.T) {
		tmp := t.TempDir()
		writeTestCatalog(t, tmp, "catalog%20source.yaml", "INTENDED")
		writeTestCatalog(t, tmp, "catalog source.yaml", "DIFFERENT")
		t.Chdir(tmp)

		code, got := runGen(t, "file://./catalog%2520source.yaml")
		if code != TestPass {
			t.Fatalf("expected TestPass (%d), got %d", TestPass, code)
		}
		if got != "INTENDED" {
			t.Errorf("expected rendered ID %q, got %q", "INTENDED", got)
		}
	})

	t.Run("unsupported URI scheme returns InternalError", func(t *testing.T) {
		code, _ := runGen(t, "ftp://example.com/catalog.yaml")
		if code != InternalError {
			t.Errorf("expected InternalError (%d), got %d", InternalError, code)
		}
	})
}
