package pluginkit

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	gemara "github.com/gemaraproj/go-gemara"
)

// orchestratorWithCatalog builds an orchestrator carrying one reference catalog
// and a PluginName, bypassing AddReferenceCatalogs' embed.FS plumbing (this
// package's tests can set the unexported field directly). The Publisher and the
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
	return &EvaluationOrchestrator{
		PluginName: "hello",
		License:    "Apache-2.0",
		referenceCatalogs: map[string]*gemara.ControlCatalog{
			id: {
				Metadata: gemara.Metadata{Id: id, Version: version},
				Controls: controls,
			},
		},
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

// grc.store serves a catalog under slug(metadata.id), so a mixed-case id must
// publish the slug: install fetches the evaluates coordinate and would otherwise
// look for a catalog that does not exist.
func TestPublishManifest_SlugsTheCatalogID(t *testing.T) {
	orch := orchestratorWithCatalog("CCC.ObjStor.CN", "2026.04", "CCC.ObjStor.C01")
	orch.Publisher = "acme"
	setCatalogAuthor(orch, "CCC.ObjStor.CN", "finos-ccc")

	m, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest: %v", err)
	}
	if len(m.Evaluates) != 1 {
		t.Fatalf("expected 1 evaluates entry, got %d", len(m.Evaluates))
	}
	if got := m.Evaluates[0].Catalog; got != "finos-ccc/ccc.objstor.cn" {
		t.Errorf("catalog = %q, want finos-ccc/ccc.objstor.cn (the grc.store slug)", got)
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

// TestPublishManifest_CopyOnImport verifies that AddEvaluationSuite does not
// mutate the shared referenceCatalogs entry: PublishManifest output must be
// byte-for-byte identical whether called before or after suite registration,
// and the importing catalog's RequirementIDs must list only the requirement ids
// of its OWN controls (not the ones it imports from another catalog).
func TestPublishManifest_CopyOnImport(t *testing.T) {
	orch := orchestratorWithImportingCatalog()

	// Capture manifest BEFORE suite registration.
	before, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest before AddEvaluationSuite: %v", err)
	}

	// Register a suite for the importing catalog (this triggers getImportedControls).
	steps := map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}

	// Capture manifest AFTER suite registration.
	after, err := orch.PublishManifest()
	if err != nil {
		t.Fatalf("PublishManifest after AddEvaluationSuite: %v", err)
	}

	// The linkage must be identical — referenceCatalogs was not mutated. (Steps
	// legitimately grows: the suite registered step keys.)
	if !reflect.DeepEqual(before.Evaluates, after.Evaluates) {
		t.Errorf("PublishManifest evaluates changed after AddEvaluationSuite:\nbefore=%+v\nafter=%+v", before.Evaluates, after.Evaluates)
	}

	// The importing catalog's RequirementIDs must contain only its OWN control's
	// requirement.
	var primaryEntry *EvaluatesDeclaration
	for i := range after.Evaluates {
		if after.Evaluates[i].Catalog == "acme/primary" {
			primaryEntry = &after.Evaluates[i]
			break
		}
	}
	if primaryEntry == nil {
		t.Fatalf("no evaluates entry for acme/primary in manifest: %+v", after.Evaluates)
	}
	if len(primaryEntry.RequirementIDs) != 1 || primaryEntry.RequirementIDs[0] != "P-1.T01" {
		t.Errorf("primary catalog RequirementIDs = %v, want [P-1.T01] (own controls only, not imports)", primaryEntry.RequirementIDs)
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

	// The hub serves namespaces in slug form, so a raw author id or override
	// like "FINOS" or "FINOS CCC" names a coordinate nothing can fetch.
	t.Run("author id that is not a slug errors", func(t *testing.T) {
		orch := orchestratorWithCatalog("some-catalog", "1.0", "REQ-1")
		orch.Publisher = "acme"
		setCatalogAuthor(orch, "some-catalog", "FINOS CCC")

		_, err := orch.PublishManifest()
		if err == nil {
			t.Fatal("expected error for a non-slug author id, got nil")
		}
		if !strings.Contains(err.Error(), "not a grc.store slug") {
			t.Errorf("expected a slug error, got: %v", err)
		}
	})

	t.Run("invalid override that is not a slug errors", func(t *testing.T) {
		orch := orchestratorWithCatalog("some-catalog", "1.0", "REQ-1")
		orch.Publisher = "acme"
		orch.CatalogNamespaces = map[string]string{"some-catalog": "FINOS"}

		_, err := orch.PublishManifest()
		if err == nil {
			t.Fatal("expected error for non-slug override, got nil")
		}
		if !strings.Contains(err.Error(), "not a valid namespace") {
			t.Errorf("expected 'not a valid namespace' error, got: %v", err)
		}
	})
}

// Two raw ids can slug to one hub coordinate even though AddReferenceCatalogs
// dedupes only the exact id. Publishing both would emit duplicate evaluates
// entries and mix one catalog's requirement ids into the other.
func TestPublishManifest_RejectsCollidingCatalogCoordinates(t *testing.T) {
	for _, pair := range [][2]string{{"a_b", "a-b"}, {"CCC.X", "ccc.x"}} {
		t.Run(pair[0]+" and "+pair[1], func(t *testing.T) {
			orch := orchestratorWithCatalog(pair[0], "1.0", "R1")
			orch.Publisher = "acme"
			setCatalogAuthor(orch, pair[0], "acme")
			orch.referenceCatalogs[pair[1]] = &gemara.ControlCatalog{
				Metadata: gemara.Metadata{Id: pair[1], Version: "1.0", Author: gemara.Actor{Id: "acme"}},
				Controls: []gemara.Control{{Id: "R2", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "R2.T01"}}}},
			}

			_, err := orch.PublishManifest()
			if err == nil {
				t.Fatalf("expected an error for %q and %q resolving to one coordinate", pair[0], pair[1])
			}
			if !strings.Contains(err.Error(), "both resolve to") {
				t.Errorf("expected a collision error, got: %v", err)
			}
		})
	}

	// Different namespaces are different coordinates, so there is no collision.
	t.Run("distinct namespaces do not collide", func(t *testing.T) {
		orch := orchestratorWithCatalog("a_b", "1.0", "R1")
		orch.Publisher = "acme"
		setCatalogAuthor(orch, "a_b", "one")
		orch.referenceCatalogs["a-b"] = &gemara.ControlCatalog{
			Metadata: gemara.Metadata{Id: "a-b", Version: "1.0", Author: gemara.Actor{Id: "two"}},
			Controls: []gemara.Control{{Id: "R2", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "R2.T01"}}}},
		}

		m, err := orch.PublishManifest()
		if err != nil {
			t.Fatalf("PublishManifest: %v", err)
		}
		if len(m.Evaluates) != 2 {
			t.Fatalf("expected 2 evaluates entries, got %d", len(m.Evaluates))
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

// TestImportedControlsReferenceTheirSourceCatalog checks that an evaluation log
// names the catalog an imported control came from, and declares that catalog
// with its version, instead of claiming the control for the importing catalog.
func TestImportedControlsReferenceTheirSourceCatalog(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	orch.config = setBasicConfig()

	steps := map[string][]gemara.AssessmentStep{
		"P-1.T01": {step_Pass},
		"I-1.T01": {step_Pass},
	}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}
	suite := orch.possibleSuites[0]
	orch.resolveImports(suite)

	evalLog, err := suite.setupEvalLog(steps)
	if err != nil {
		t.Fatalf("setupEvalLog: %v", err)
	}
	want := map[string]string{"P-1": "primary", "I-1": "imported"}
	for _, evaluation := range evalLog.Evaluations {
		ref, ok := want[evaluation.Control.EntryId]
		if !ok {
			t.Errorf("unexpected control %q in the log", evaluation.Control.EntryId)
			continue
		}
		if evaluation.Control.ReferenceId != ref {
			t.Errorf("control %s: reference-id = %q, want %q", evaluation.Control.EntryId, evaluation.Control.ReferenceId, ref)
		}
		for _, assessment := range evaluation.AssessmentLogs {
			if assessment.Requirement.ReferenceId != ref {
				t.Errorf("requirement %s: reference-id = %q, want %q", assessment.Requirement.EntryId, assessment.Requirement.ReferenceId, ref)
			}
		}
		delete(want, evaluation.Control.EntryId)
	}
	if len(want) != 0 {
		t.Errorf("controls missing from the log: %v", want)
	}

	orch.stampEvaluationLog(suite)
	wantRefs := []gemara.MappingReference{
		{Id: "primary", Title: "primary", Version: "1.0"},
		{Id: "imported", Title: "imported", Version: "2.0"},
	}
	if got := suite.EvaluationLog.Metadata.MappingReferences; !reflect.DeepEqual(got, wantRefs) {
		t.Errorf("mapping-references = %+v, want %+v", got, wantRefs)
	}
}

// TestImportedControls_OwnControlWins checks a control id the importing catalog
// also defines: it is evaluated once, as the importing catalog's own control,
// with that catalog's requirements and reference-id.
func TestImportedControls_OwnControlWins(t *testing.T) {
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary", Version: "1.0"},
		Controls: []gemara.Control{{Id: "X-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "X-1.OWN"}}}},
		Imports: []gemara.MultiEntryMapping{{
			ReferenceId: "imported",
			Entries:     []gemara.ArtifactMapping{{ReferenceId: "X-1"}, {ReferenceId: "I-1"}},
		}},
	}
	imported := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "imported", Version: "2.0"},
		Controls: []gemara.Control{
			{Id: "X-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "X-1.IMPORTED"}}},
			{Id: "I-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "I-1.T01"}}},
		},
	}
	orch := &EvaluationOrchestrator{referenceCatalogs: map[string]*gemara.ControlCatalog{"primary": primary, "imported": imported}}
	orch.config = setBasicConfig()
	steps := map[string][]gemara.AssessmentStep{"X-1.OWN": {step_Pass}, "X-1.IMPORTED": {step_Pass}, "I-1.T01": {step_Pass}}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}
	suite := orch.possibleSuites[0]
	orch.resolveImports(suite)

	evalLog, err := suite.setupEvalLog(steps)
	if err != nil {
		t.Fatalf("setupEvalLog: %v", err)
	}
	var x1 []*gemara.ControlEvaluation
	for _, evaluation := range evalLog.Evaluations {
		if evaluation.Control.EntryId == "X-1" {
			x1 = append(x1, evaluation)
		}
	}
	if len(x1) != 1 {
		t.Fatalf("X-1 evaluated %d times, want once", len(x1))
	}
	if x1[0].Control.ReferenceId != "primary" {
		t.Errorf("X-1 reference-id = %q, want primary", x1[0].Control.ReferenceId)
	}
	if len(x1[0].AssessmentLogs) != 1 || x1[0].AssessmentLogs[0].Requirement.EntryId != "X-1.OWN" {
		t.Errorf("X-1 should carry only its own requirement, got %+v", x1[0].AssessmentLogs)
	}
}

// TestGetImportedControls_FirstImportWins checks that a control id imported
// from two catalogs is taken once, from the first import, and that its
// recorded source matches the copy that is kept.
func TestGetImportedControls_FirstImportWins(t *testing.T) {
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary"},
		Imports: []gemara.MultiEntryMapping{
			{ReferenceId: "first", Entries: []gemara.ArtifactMapping{{ReferenceId: "D-1"}}},
			{ReferenceId: "second", Entries: []gemara.ArtifactMapping{{ReferenceId: "D-1"}}},
		},
	}
	first := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: "first"}, Controls: []gemara.Control{{Id: "D-1", Title: "from first"}}}
	second := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: "second"}, Controls: []gemara.Control{{Id: "D-1", Title: "from second"}}}

	got := getImportedControls(primary, map[string]*gemara.ControlCatalog{"first": first, "second": second})

	if len(got.controls) != 1 || got.controls[0].Title != "from first" {
		t.Errorf("controls = %+v, want only the copy from first", got.controls)
	}
	if got.from["D-1"] != "first" {
		t.Errorf("D-1 source = %q, want first", got.from["D-1"])
	}
	if _, ok := got.catalogs["second"]; ok {
		t.Errorf("second contributed no control, so it should not be a mapping-reference")
	}
	if !reflect.DeepEqual(got.duplicates, []string{"D-1"}) {
		t.Errorf("duplicates = %v, want [D-1]", got.duplicates)
	}
}

// TestImportedGrcStoreCatalog_VersionFromCoordinate checks that the version
// fallback from #489 also covers an imported grc.store catalog whose metadata
// has no version: it is stored under its coordinate, and the reference takes
// the version from there while keeping the id the log entries use.
func TestImportedGrcStoreCatalog_VersionFromCoordinate(t *testing.T) {
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary", Version: "1.0"},
		Controls: []gemara.Control{{Id: "P-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "P-1.T01"}}}},
		Imports:  []gemara.MultiEntryMapping{{ReferenceId: "imported", Entries: []gemara.ArtifactMapping{{ReferenceId: "I-1"}}}},
	}
	imported := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "imported"},
		Controls: []gemara.Control{{Id: "I-1", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "I-1.T01"}}}},
	}
	orch := &EvaluationOrchestrator{referenceCatalogs: map[string]*gemara.ControlCatalog{
		"primary":              primary,
		"acme/imported@v2.1.0": imported,
	}}
	orch.config = setBasicConfig()
	steps := map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}, "I-1.T01": {step_Pass}}
	if err := orch.AddEvaluationSuite("primary", nil, steps); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}
	suite := orch.possibleSuites[0]
	orch.resolveImports(suite)
	orch.stampEvaluationLog(suite)

	want := []gemara.MappingReference{
		{Id: "primary", Title: "primary", Version: "1.0"},
		{Id: "imported", Title: "imported", Version: "v2.1.0"},
	}
	if got := suite.EvaluationLog.Metadata.MappingReferences; !reflect.DeepEqual(got, want) {
		t.Errorf("mapping-references = %+v, want %+v", got, want)
	}
}
