package pluginkit

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	gemara "github.com/gemaraproj/go-gemara"
)

// orchestratorWithCatalog builds an orchestrator carrying one reference catalog,
// a suite registered on it (PublishManifest claims per suite) and a PluginName,
// bypassing AddReferenceCatalogs' embed.FS plumbing (this package's tests can
// set the unexported fields directly). The Publisher and the
// catalog's author are left to the caller so fail-closed cases can omit them.
//
// Each control gets one assessment requirement, id "<control-id>.T01". The two
// id spaces are kept deliberately distinct: requirement_ids is requirement ids,
// so a test that let them coincide would pass even if the manifest emitted
// control ids.
func orchestratorWithCatalog(id, version string, controlIDs ...string) *EvaluationOrchestrator {
	controls := make([]gemara.Control, 0, len(controlIDs))
	for _, cid := range controlIDs {
		controls = append(controls, gemara.Control{
			Id:                     cid,
			AssessmentRequirements: []gemara.AssessmentRequirement{{Id: cid + ".T01"}},
		})
	}
	catalog := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: id, Version: version},
		Controls: controls,
	}
	// The suite is appended directly: AddEvaluationSuite would reject the
	// malformed catalogs the fail-closed cases build.
	return &EvaluationOrchestrator{
		PluginName:        "hello",
		License:           "Apache-2.0",
		referenceCatalogs: map[string]*gemara.ControlCatalog{id: catalog},
		possibleSuites:    []*EvaluationSuite{{CatalogId: id, catalog: catalog, source: catalog}},
	}
}

// setCatalogAuthor sets a reference catalog's metadata.author.id, the source of
// truth for the catalog's owning namespace in the publish manifest.
func setCatalogAuthor(orch *EvaluationOrchestrator, catalogID, authorID string) {
	c := orch.referenceCatalogs[catalogID]
	c.Metadata.Author = gemara.Actor{Id: authorID}
}

func TestPublishManifest_DerivesEverythingFromFieldsAndCatalog(t *testing.T) {
	orch := orchestratorWithCatalog("ccc.build.cn", "2026.04", "CCC.Build.C02", "CCC.Build.C01", "CCC.Build.C01")
	orch.Publisher = "acme"
	// The plugin author also owns the catalog it evaluates: author.id == publisher.
	setCatalogAuthor(orch, "ccc.build.cn", "acme")

	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	// coordinate = Publisher + "/" + PluginName.
	if m.Coordinate != "acme/hello" {
		t.Errorf("coordinate = %q, want acme/hello", m.Coordinate)
	}
	if len(m.Evaluates) != 1 {
		t.Fatalf("expected 1 evaluates entry, got %d", len(m.Evaluates))
	}
	e := m.Evaluates[0]
	// catalog namespace = the catalog's own author.id; id + version from the catalog.
	if e.Catalog != "acme/ccc.build.cn" {
		t.Errorf("catalog = %q, want acme/ccc.build.cn", e.Catalog)
	}
	if e.CatalogVersion != "2026.04" {
		t.Errorf("catalog_version = %q", e.CatalogVersion)
	}
	// Assessment-requirement ids, deduplicated and sorted (deterministic for the
	// signed config blob) — not the control ids they hang off.
	want := []string{"CCC.Build.C01.T01", "CCC.Build.C02.T01"}
	if len(e.RequirementIDs) != len(want) || e.RequirementIDs[0] != want[0] || e.RequirementIDs[1] != want[1] {
		t.Errorf("requirement_ids = %v, want %v (deduped + sorted)", e.RequirementIDs, want)
	}
}

func TestPublishManifest_FailsClosed(t *testing.T) {
	t.Run("no publisher", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1", "R1") // PluginName set, Publisher not
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "Publisher") {
			t.Fatalf("expected a Publisher error, got %v", err)
		}
	})
	t.Run("no plugin name", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1", "R1")
		orch.PluginName = ""
		orch.Publisher = "acme"
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "PluginName") {
			t.Fatalf("expected a PluginName error, got %v", err)
		}
	})
	t.Run("no reference catalogs", func(t *testing.T) {
		orch := &EvaluationOrchestrator{Publisher: "acme", PluginName: "hello", License: "Apache-2.0"}
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "no catalogs") {
			t.Fatalf("expected a no-catalogs error, got %v", err)
		}
	})
	t.Run("catalog with no version", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "", "R1") // empty metadata.version
		orch.Publisher = "acme"
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "metadata.version") {
			t.Fatalf("expected a metadata.version error, got %v", err)
		}
	})
	t.Run("catalog with no controls", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1") // no controls
		orch.Publisher = "acme"
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "no assessment requirements") {
			t.Fatalf("expected a no-assessment-requirements error, got %v", err)
		}
	})
	t.Run("catalog whose controls carry no assessment requirements", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1", "R1")
		orch.Publisher = "acme"
		setCatalogAuthor(orch, "c", "acme")
		// Controls but nothing to link: requirement_ids would be empty, and the
		// hub rejects an evaluates entry with no requirement ids.
		orch.referenceCatalogs["c"].Controls[0].AssessmentRequirements = nil
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "no assessment requirements") {
			t.Fatalf("expected a no-assessment-requirements error, got %v", err)
		}
	})
	t.Run("catalog with no author id and no override", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1", "R1") // version + controls, but no author, no override
		orch.Publisher = "acme"
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "author.id") {
			t.Fatalf("expected an author.id error (no fabricated namespace), got %v", err)
		}
	})
	t.Run("no license", func(t *testing.T) {
		orch := orchestratorWithCatalog("c", "1", "R1")
		orch.Publisher = "acme"
		setCatalogAuthor(orch, "c", "acme")
		orch.License = "" // otherwise publishable, but grc.store requires a license
		if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "License") {
			t.Fatalf("expected a License error, got %v", err)
		}
	})
}

// orchestratorWithImportingCatalog builds an orchestrator with two reference
// catalogs: "primary" imports one control from "imported".  The importing
// catalog has its own control P-1 plus one imported control I-1.
func orchestratorWithImportingCatalog() *EvaluationOrchestrator {
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary", Version: "1.0", Author: gemara.Actor{Id: "acme"}},
		Controls: []gemara.Control{{Id: "P-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "P-1.T01"}}}},
		Imports: []gemara.MultiEntryMapping{
			{
				ReferenceId: "imported",
				Entries:     []gemara.ArtifactMapping{{ReferenceId: "I-1"}},
			},
		},
	}
	imported := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "imported", Version: "2.0", Author: gemara.Actor{Id: "acme"}},
		Controls: []gemara.Control{
			{Id: "I-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "I-1.T01"}}},
			{Id: "I-2", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "I-2.T01"}}},
		},
	}
	return &EvaluationOrchestrator{
		PluginName: "hello",
		Publisher:  "acme",
		License:    "Apache-2.0",
		referenceCatalogs: map[string]*gemara.ControlCatalog{
			"primary":  primary,
			"imported": imported,
		},
	}
}

// TestPublishManifest_ClaimsPerSuite covers REV-1241: with "primary" importing
// I-1 from "imported" and one suite on "primary", the manifest names only
// primary and claims exactly what that suite evaluates, its own P-1.T01 plus
// the imported I-1.T01. "imported" is loaded only as an import source, so it
// gets no claim and I-2.T01 is not claimed at all.
func TestPublishManifest_ClaimsPerSuite(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	steps := map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}

	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	want := []EvaluatesDeclaration{{
		Catalog:        "acme/primary",
		CatalogVersion: "1.0",
		RequirementIDs: []string{"I-1.T01", "P-1.T01"},
	}}
	if !reflect.DeepEqual(m.Evaluates, want) {
		t.Errorf("evaluates = %+v, want %+v", m.Evaluates, want)
	}
	// Claiming must not mutate the shared catalog (copy-on-import).
	if n := len(orch.referenceCatalogs["primary"].Controls); n != 1 {
		t.Errorf("primary catalog has %d controls after PublishManifest, want 1", n)
	}
}

// TestPublishManifest_MultipleSuites registers suites on both catalogs, the
// importer first, so the output order must come from the sort, not from
// registration. The import source is claimed in full by its own suite, and an
// id that "primary" both owns and imports is claimed once.
func TestPublishManifest_MultipleSuites(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	primary := orch.referenceCatalogs["primary"]
	primary.Controls = append(primary.Controls, gemara.Control{
		Id: "P-2", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "I-1.T01"}},
	})
	steps := map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}}
	for _, id := range []string{"primary", "imported"} {
		if err := orch.AddEvaluationSuite(id, nil, steps); err != nil {
			t.Fatalf("AddEvaluationSuite(%s): %v", id, err)
		}
	}

	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	want := []EvaluatesDeclaration{
		{Catalog: "acme/imported", CatalogVersion: "2.0", RequirementIDs: []string{"I-1.T01", "I-2.T01"}},
		{Catalog: "acme/primary", CatalogVersion: "1.0", RequirementIDs: []string{"I-1.T01", "P-1.T01"}},
	}
	if !reflect.DeepEqual(m.Evaluates, want) {
		t.Errorf("evaluates = %+v, want %+v", m.Evaluates, want)
	}
}

// TestPublishManifest_UnmatchedImportsNotClaimed: an import naming a catalog
// that is not loaded, or a control the source lacks, resolves to nothing in
// Mobilize, so the claim is the catalog's own requirements only.
func TestPublishManifest_UnmatchedImportsNotClaimed(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	primary := orch.referenceCatalogs["primary"]
	primary.Imports = []gemara.MultiEntryMapping{
		{ReferenceId: "not-loaded", Entries: []gemara.ArtifactMapping{{ReferenceId: "X-1"}}},
		{ReferenceId: "imported", Entries: []gemara.ArtifactMapping{{ReferenceId: "I-9"}}},
	}
	if err := orch.AddEvaluationSuite("primary", nil, map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}}); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}
	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	if len(m.Evaluates) != 1 || !reflect.DeepEqual(m.Evaluates[0].RequirementIDs, []string{"P-1.T01"}) {
		t.Errorf("evaluates = %+v, want one claim on primary with [P-1.T01]", m.Evaluates)
	}
}

// TestPublishManifest_EmbeddedCatalogWithoutSuiteNotClaimed pins the mixed
// case: a declared coordinate keeps the manifest publishable, and an embedded
// catalog with no suite of its own is not claimed, because nothing evaluates it.
func TestPublishManifest_EmbeddedCatalogWithoutSuiteNotClaimed(t *testing.T) {
	orch := orchestratorWithImportingCatalog() // embedded catalogs, no suite on them
	if err := orch.AddCatalogs("openssf/osps-baseline@v1"); err != nil {
		t.Fatal(err)
	}
	if err := orch.AddEvaluationSuite("openssf/osps-baseline@v1", nil, map[string][]gemara.AssessmentStep{"OSPS-AC-01.01": {step_Pass}}); err != nil {
		t.Fatal(err)
	}
	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	if len(m.Evaluates) != 0 || !reflect.DeepEqual(m.Catalogs, []string{"openssf/osps-baseline@v1"}) {
		t.Errorf("manifest = %+v, want the declared coordinate and no embedded claims", m)
	}
}

func TestPublishManifest_NoSuitesFailsClosed(t *testing.T) {
	orch := orchestratorWithImportingCatalog() // catalogs loaded, no suite registered
	if _, err := orch.PublishManifest(); err == nil || !strings.Contains(err.Error(), "no evaluation suites") {
		t.Fatalf("expected a no-evaluation-suites error, got %v", err)
	}
}

// TestPublishManifest_CatalogNamespaces verifies the namespace resolution:
// the catalog's own author.id is the default source of truth, an explicit
// CatalogNamespaces entry overrides it, and invalid overrides (empty or
// containing "/") are rejected. The plugin's Publisher is NEVER used as a
// catalog namespace.
func TestPublishManifest_CatalogNamespaces(t *testing.T) {
	t.Run("override wins over author.id", func(t *testing.T) {
		orch := orchestratorWithCatalog("osps-baseline", "2025.01", "OSPS-AC-01")
		orch.Publisher = "communityorg"
		setCatalogAuthor(orch, "osps-baseline", "openssf")
		orch.CatalogNamespaces = map[string]string{"osps-baseline": "ossf-mirror"}

		m, err := orch.PublishManifest()
		if err != nil {
			t.Fatalf("PublishManifest: %v", err)
		}
		if len(m.Evaluates) != 1 {
			t.Fatalf("expected 1 evaluates entry, got %d", len(m.Evaluates))
		}
		if m.Evaluates[0].Catalog != "ossf-mirror/osps-baseline" {
			t.Errorf("catalog = %q, want ossf-mirror/osps-baseline", m.Evaluates[0].Catalog)
		}
	})

	t.Run("uses catalog author.id, not the plugin publisher", func(t *testing.T) {
		// A community plugin (publisher "communityorg") evaluating OpenSSF's
		// catalog must link to openssf/..., NOT communityorg/...
		orch := orchestratorWithCatalog("osps-baseline", "2025.10", "OSPS-AC-01")
		orch.Publisher = "communityorg"
		setCatalogAuthor(orch, "osps-baseline", "openssf")

		m, err := orch.PublishManifest()
		if err != nil {
			t.Fatalf("PublishManifest: %v", err)
		}
		if m.Evaluates[0].Catalog != "openssf/osps-baseline" {
			t.Errorf("catalog = %q, want openssf/osps-baseline (author, not publisher)", m.Evaluates[0].Catalog)
		}
	})

	t.Run("invalid override containing slash errors", func(t *testing.T) {
		orch := orchestratorWithCatalog("some-catalog", "1.0", "REQ-1")
		orch.Publisher = "acme"
		orch.CatalogNamespaces = map[string]string{"some-catalog": "bad/namespace"}

		_, err := orch.PublishManifest()
		if err == nil {
			t.Fatal("expected error for override containing '/', got nil")
		}
		if !strings.Contains(err.Error(), "not a valid namespace") {
			t.Errorf("expected 'not a valid namespace' error, got: %v", err)
		}
	})

	t.Run("invalid override that is empty string errors", func(t *testing.T) {
		orch := orchestratorWithCatalog("some-catalog", "1.0", "REQ-1")
		orch.Publisher = "acme"
		orch.CatalogNamespaces = map[string]string{"some-catalog": "   "}

		_, err := orch.PublishManifest()
		if err == nil {
			t.Fatal("expected error for empty override, got nil")
		}
		if !strings.Contains(err.Error(), "not a valid namespace") {
			t.Errorf("expected 'not a valid namespace' error, got: %v", err)
		}
	})
}

// TestAddEvaluationSuite_ImportedControlsStillEvaluated verifies that the
// copy-on-import change does not change evaluation behavior: a suite for a
// catalog that imports controls from another catalog still evaluates the
// imported controls once Mobilize has resolved them.
func TestAddEvaluationSuite_ImportedControlsStillEvaluated(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	orch.config = setBasicConfig()

	// Register steps covering both the own control and the imported one.
	steps := map[string][]gemara.AssessmentStep{
		"P-1": {step_Pass},
		"I-1": {step_Pass},
	}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}

	if len(orch.possibleSuites) != 1 {
		t.Fatalf("expected 1 suite, got %d", len(orch.possibleSuites))
	}
	suite := orch.possibleSuites[0]
	orch.resolveImports(suite)

	// The suite's catalog must contain both the own control and the imported one.
	controlIDs := make(map[string]bool)
	for _, c := range suite.catalog.Controls {
		controlIDs[c.Id] = true
	}
	if !controlIDs["P-1"] {
		t.Errorf("suite catalog missing own control P-1; controls = %v", suite.catalog.Controls)
	}
	if !controlIDs["I-1"] {
		t.Errorf("suite catalog missing imported control I-1; controls = %v", suite.catalog.Controls)
	}
}

func TestDeclaredCatalogs(t *testing.T) {
	v := &EvaluationOrchestrator{}
	if got := v.DeclaredCatalogs(); got != nil {
		t.Fatalf("no AddCatalogs: got %v, want nil", got)
	}
	// No Publisher or License: DeclaredCatalogs has none of PublishManifest's checks.
	want := []string{"openssf/osps-baseline@v2026.08.26", "acme/other@v1"}
	if err := v.AddCatalogs(want...); err != nil {
		t.Fatal(err)
	}
	if got := v.DeclaredCatalogs(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v in declaration order", got, want)
	}
}
