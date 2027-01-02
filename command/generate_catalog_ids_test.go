package command

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	hclog "github.com/hashicorp/go-hclog"
)

// idTemplateGo places catalog ids where the plugin templates place them: in
// Go string literals, in a line comment and in an identifier.
const idTemplateGo = `package main

var steps = map[string][]int{
{{- range .Requirements }}
	"{{ .Id }}": {
		/* {{ .Text }} */
		1,
	},
{{- end }}
{{- range .Imports }}
	// {{ .ReferenceId }}
	{{- range .Entries }}
	"{{ .ReferenceId }}": {1},
	{{- end }}
{{- end }}
}

var Suite_{{ .Metadata.Id | snake_case }} = steps

func add(string, ...string) {}

func main() { add("{{ .Metadata.Id }}") }
`

// idTemplateYAML places catalog ids where the example config template places
// them: in a quoted flow list and in plain list items.
const idTemplateYAML = `catalogs: ["{{ .Metadata.Id }}"]
applicability:{{ range .ApplicabilityCategories }}
  - {{ . }}{{ end }}
`

type catalogIDs struct {
	metadata      string
	requirement   string
	applicability string
	importRef     string
	importEntry   string
}

func (ids catalogIDs) yaml() string {
	q := strconv.Quote
	return "metadata:\n" +
		"  id: " + q(ids.metadata) + "\n" +
		"  version: 1.0.0\n" +
		"  description: test catalog\n" +
		"  author: {id: test, name: Test, type: Human}\n" +
		"title: Test Catalog\n" +
		"imports:\n" +
		"  - reference-id: " + q(ids.importRef) + "\n" +
		"    entries:\n" +
		"      - reference-id: " + q(ids.importEntry) + "\n" +
		"controls:\n" +
		"  - id: CCC.Core.C01\n" +
		"    title: Control 1\n" +
		"    objective: o\n" +
		"    assessment-requirements:\n" +
		"      - id: " + q(ids.requirement) + "\n" +
		"        text: requirement text\n" +
		"        applicability: [" + q(ids.applicability) + "]\n"
}

func validCatalogIDs() catalogIDs {
	return catalogIDs{
		metadata:      "CCC.Core",
		requirement:   "CCC.Core.C01.TR01",
		applicability: "tlp-green",
		importRef:     "OSPS",
		importEntry:   "OSPS-AC-01.01",
	}
}

func generateFromCatalogIDs(t *testing.T, ids catalogIDs) (code int, outDir, log string) {
	t.Helper()
	templatesDir := t.TempDir()
	for name, content := range map[string]string{
		"main.go.tmpl":            idTemplateGo,
		"example-config.yml.tmpl": idTemplateYAML,
	} {
		if err := os.WriteFile(filepath.Join(templatesDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(source, []byte(ids.yaml()), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir = t.TempDir()
	var buf bytes.Buffer
	logger := hclog.New(&hclog.LoggerOptions{Output: &buf, Level: hclog.Error})
	code = generatePlugin(logger, PluginConfig{
		TemplatesDir: templatesDir,
		SourcePath:   source,
		OutputDir:    outDir,
		ServiceName:  "svc",
		Organization: "org",
	})
	return code, outDir, buf.String()
}

func TestGeneratePlugin_RejectsCatalogIDsThatAreNotPlainIdentifiers(t *testing.T) {
	tests := []struct {
		name  string
		field string
		bad   string
		set   func(*catalogIDs, string)
	}{
		{
			name:  "quote breakout in metadata id",
			field: "metadata.id",
			bad:   `x", func() string { os.WriteFile("/tmp/MARKER", []byte("pwned"), 0644); return "y" }(), "z`,
			set:   func(ids *catalogIDs, v string) { ids.metadata = v },
		},
		{
			name:  "newline and code in requirement id",
			field: "assessment requirement id",
			bad:   "R1\": {1},\n}\nfunc init() { panic(\"pwned\") }\nvar _ = map[string][]int{\n\"R2",
			set:   func(ids *catalogIDs, v string) { ids.requirement = v },
		},
		{
			name:  "line comment escape in import reference-id",
			field: "imports reference-id",
			bad:   "OSPS\n\t\"x\": {func() int { panic(\"pwned\") }()},\n\t//",
			set:   func(ids *catalogIDs, v string) { ids.importRef = v },
		},
		{
			name:  "quote breakout in import entry reference-id",
			field: "imports entry reference-id",
			bad:   `E1": {func() int { panic("pwned") }()}, "E2`,
			set:   func(ids *catalogIDs, v string) { ids.importEntry = v },
		},
		{
			name:  "newline in applicability",
			field: "applicability",
			bad:   "tlp-green\nplugin: attacker/plugin",
			set:   func(ids *catalogIDs, v string) { ids.applicability = v },
		},
		{
			name:  "backslash in metadata id",
			field: "metadata.id",
			bad:   `CCC\`,
			set:   func(ids *catalogIDs, v string) { ids.metadata = v },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ids := validCatalogIDs()
			tc.set(&ids, tc.bad)
			code, outDir, log := generateFromCatalogIDs(t, ids)
			if code == TestPass {
				t.Fatalf("generation passed for %s %q, want it rejected", tc.field, tc.bad)
			}
			for _, want := range []string{tc.field, strconv.Quote(tc.bad)} {
				if !strings.Contains(log, want) {
					t.Errorf("want the error to contain %s, got:\n%s", want, log)
				}
			}
			entries, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("want no files written, got %d entries in %s", len(entries), outDir)
			}
		})
	}
}

func TestGeneratePlugin_AcceptsRealWorldCatalogIDs(t *testing.T) {
	for _, ids := range []catalogIDs{
		validCatalogIDs(),
		{
			metadata:      "OSPS-B",
			requirement:   "OSPS-AC-01.01",
			applicability: "Maturity Level 1",
			importRef:     "CCC",
			importEntry:   "CCC.Core.C01",
		},
		{
			// Ids with a space and a "/" have generated compiling plugins
			// since snake_case was added, so they must keep working.
			metadata:      "acme/my cat",
			requirement:   "PrivProj.SDK.CP01",
			applicability: "tlp_amber",
			importRef:     "ISO-27001",
			importEntry:   "2013 A.11.1.1",
		},
		{
			metadata:      "Größe_1",
			requirement:   "C1.R1",
			applicability: "maturity-1",
			importRef:     "NIST-800-53",
			importEntry:   "AC-4",
		},
	} {
		t.Run(ids.metadata, func(t *testing.T) {
			code, outDir, log := generateFromCatalogIDs(t, ids)
			if code != TestPass {
				t.Fatalf("exit code = %d, want %d\n%s", code, TestPass, log)
			}
			src, err := os.ReadFile(filepath.Join(outDir, "main.go"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(src), strconv.Quote(ids.requirement)) {
				t.Errorf("want requirement id %q in main.go:\n%s", ids.requirement, src)
			}
		})
	}
}
