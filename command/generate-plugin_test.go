package command

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
)

func TestRenderStaticScaffoldFile(t *testing.T) {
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

			file := scaffoldFile{source: srcPath, name: "testfile.yaml"}
			if err := renderScaffoldFile(&file, data); err != nil {
				t.Fatal(err)
			}
			if err := writeScaffold(outDir, []scaffoldFile{file}); err != nil {
				t.Fatal(err)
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

func TestStaticScaffoldFilePreservesMode(t *testing.T) {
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
	file := scaffoldFile{source: srcPath, name: "script.sh"}
	if err := renderScaffoldFile(&file, data); err != nil {
		t.Fatal(err)
	}
	if err := writeScaffold(outDir, []scaffoldFile{file}); err != nil {
		t.Fatal(err)
	}

	fi, err := os.Stat(filepath.Join(outDir, "script.sh"))
	if err != nil {
		t.Fatalf("failed to stat output file: %v", err)
	}

	if fi.Mode().Perm() != 0755 {
		t.Errorf("expected mode 0755, got %o", fi.Mode().Perm())
	}
}

func TestRenderStaticScaffoldFileMissingSource(t *testing.T) {
	data := CatalogData{ServiceName: "svc", Organization: "org"}
	file := scaffoldFile{source: filepath.Join(t.TempDir(), "missing.yaml"), name: "file.yaml"}
	err := renderScaffoldFile(&file, data)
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
		writtenCatalog, err := os.ReadFile(filepath.Join(outDir, "data", "catalogs", "catalog_INTENDED_1_0_0.yaml"))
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

// TestGeneratePlugin_DependencyUpdateErrorVisibleAtErrorLevel verifies issue #479:
// when updateGeneratedPluginDependencies fails (during go get or go mod tidy),
// generatePlugin must log an actionable diagnostic at Error level so it is visible
// under the CLI default `-l error` log level, return InternalError (3), and leave
// the scaffolded plugin files intact on disk.
func TestGeneratePlugin_DependencyUpdateErrorVisibleAtErrorLevel(t *testing.T) {
	origExecCommand := execCommand
	t.Cleanup(func() { execCommand = origExecCommand })

	tests := []struct {
		name           string
		failStep       string
		underlyingErr  string
		wantCmdCount   int
		wantErrContext string
	}{
		{
			name:           "go get failure",
			failStep:       "get",
			underlyingErr:  "simulated go get failure: executable file not found",
			wantCmdCount:   1,
			wantErrContext: "failed to get latest privateer-sdk",
		},
		{
			name:           "go mod tidy failure",
			failStep:       "mod",
			underlyingErr:  "simulated go mod tidy failure: network disabled",
			wantCmdCount:   2,
			wantErrContext: "failed to tidy go.mod",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prevExec := execCommand
			t.Cleanup(func() { execCommand = prevExec })

			var calls [][]string
			execCommand = func(dir string, name string, args ...string) error {
				calls = append(calls, append([]string{name}, args...))
				if len(args) > 0 && args[0] == tc.failStep {
					return errors.New(tc.underlyingErr)
				}
				return nil
			}

			catalogDir := t.TempDir()
			sourcePath := writeTestCatalog(t, catalogDir, "catalog.yaml", "DEP-TEST")

			templatesDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(templatesDir, "go.mod.tmpl"), []byte("module github.com/{{.Organization}}/{{.ServiceName}}\n\ngo 1.24\n"), 0644); err != nil {
				t.Fatalf("failed to write go.mod template: %v", err)
			}
			if err := os.WriteFile(filepath.Join(templatesDir, "main.go.tmpl"), []byte("package main\n// {{.Metadata.Id}}\n"), 0644); err != nil {
				t.Fatalf("failed to write main.go template: %v", err)
			}

			outDir := filepath.Join(t.TempDir(), "out-plugin")
			var logBuf bytes.Buffer
			logger := hclog.New(&hclog.LoggerOptions{
				Level:  hclog.Error,
				Output: &logBuf,
			})

			code := generatePlugin(logger, PluginConfig{
				TemplatesDir: templatesDir,
				SourcePath:   sourcePath,
				OutputDir:    outDir,
				ServiceName:  "dep-svc",
				Organization: "dep-org",
			})

			if code != InternalError {
				t.Fatalf("expected InternalError (%d), got %d", InternalError, code)
			}
			if len(calls) != tc.wantCmdCount {
				t.Errorf("expected %d execCommand call(s), got %d (%v)", tc.wantCmdCount, len(calls), calls)
			}

			logged := logBuf.String()
			for _, want := range []string{
				"[ERROR]",
				"plugin generated, but updating its dependencies failed:",
				tc.wantErrContext,
				tc.underlyingErr,
				"run `go get github.com/privateerproj/privateer-sdk@latest && go mod tidy` in " + outDir,
			} {
				if !strings.Contains(logged, want) {
					t.Errorf("expected error log to contain %q, got:\n%s", want, logged)
				}
			}

			for _, relPath := range []string{
				"go.mod",
				"main.go",
				filepath.Join("data", "catalogs", "catalog_DEP_TEST_1_0_0.yaml"),
			} {
				if _, err := os.Stat(filepath.Join(outDir, relPath)); err != nil {
					t.Errorf("expected generated file %s to remain on disk: %v", relPath, err)
				}
			}
		})
	}
}

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{
		"CCC":       "CCC",
		"osps-b.v2": "osps_b_v2",
		"1.0.0":     "1_0_0",
		"my cat":    "my_cat",
		"acme/cat":  "acme_cat",
		" padded ":  "padded",
		"Größe_1":   "Größe_1",
		"a@b:c":     "a_b_c",
	} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

// generatedPlanCatalog is a catalog that used to make the generated plugin
// fail to compile: its id has a space and a "/", two controls share a
// requirement id, and a requirement's text contains "*/".
const generatedPlanCatalog = `metadata:
  id: acme/my cat
  version: 1.0.0
  description: test catalog
  author: {id: test, name: Test, type: Human}
title: Test Catalog
controls:
  - id: C1
    title: Control 1
    objective: o
    assessment-requirements:
      - id: C1.R1
        text: "Workflows in .github/workflows/**/*.yml are pinned."
        applicability: [tlp-green]
  - id: C2
    title: Control 2
    objective: o
    assessment-requirements:
      - id: C1.R1
        text: the same id again
        applicability: [tlp-red]
      - id: C2.R1
        text: plain text
        applicability: [tlp-green]
`

// planTemplate renders the step map the way the plugin template does: one
// entry per requirement, its text in a block comment, in a variable named
// after the catalog id.
const planTemplate = `package plans

var Suite_{{ .Metadata.Id | snake_case }} = map[string][]int{
{{- range .Requirements }}
	"{{ .Id }}": {
		/* {{ .Text }} */
		1,
	},
{{- end }}
}
`

func TestGeneratePlugin_CatalogContentStillCompiles(t *testing.T) {
	templatesDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(templatesDir, "plans.go.tmpl"), []byte(planTemplate), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(source, []byte(generatedPlanCatalog), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	var log bytes.Buffer
	logger := hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})
	code := generatePlugin(logger, PluginConfig{TemplatesDir: templatesDir, SourcePath: source, OutputDir: outDir, ServiceName: "svc", Organization: "org"})
	if code != TestPass {
		t.Fatalf("exit code = %d, want %d\n%s", code, TestPass, log.String())
	}

	src, err := os.ReadFile(filepath.Join(outDir, "plans.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "plans.go", src, parser.AllErrors)
	if err != nil {
		t.Fatalf("generated code does not parse: %v\n%s", err, src)
	}
	// Type-checking finds the duplicate map key that parsing does not.
	pkg, err := (&types.Config{}).Check("plans", fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatalf("generated code does not compile: %v\n%s", err, src)
	}
	if pkg.Scope().Lookup("Suite_acme_my_cat") == nil {
		t.Errorf("want variable Suite_acme_my_cat, got scope %v", pkg.Scope().Names())
	}
	if got := strings.Count(string(src), `"C1.R1"`); got != 1 {
		t.Errorf("C1.R1 is listed %d times, want once:\n%s", got, src)
	}
	if !strings.Contains(string(src), ".github/workflows/** /*.yml") {
		t.Errorf("want the requirement text kept with its comment end broken up:\n%s", src)
	}
	if _, err := os.Stat(filepath.Join(outDir, "data", "catalogs", "catalog_acme_my_cat_1_0_0.yaml")); err != nil {
		t.Errorf("want the catalog written under a flat name: %v", err)
	}
}

func TestGetAssessmentRequirements_KeepsApplicabilityOfReusedIds(t *testing.T) {
	data := CatalogData{}
	data.Controls = []gemara.Control{
		{Id: "C1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "R1", Text: "first", Applicability: []string{"a"}}}},
		{Id: "C2", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "R1", Text: "second", Applicability: []string{"b"}}}},
	}
	if err := data.getAssessmentRequirements(); err != nil {
		t.Fatal(err)
	}
	if len(data.Requirements) != 1 || data.Requirements[0].Text != "first" {
		t.Errorf("requirements = %v, want only the first use of R1", data.Requirements)
	}
	if strings.Join(data.ApplicabilityCategories, ",") != "a,b" {
		t.Errorf("applicability categories = %v, want a,b", data.ApplicabilityCategories)
	}
}
