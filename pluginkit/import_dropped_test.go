package pluginkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/hashicorp/go-hclog"
)

// resolveWithErrorLog registers the importing catalog's suite and resolves its
// imports with a logger at the default error level, returning what it logged.
func resolveWithErrorLog(t *testing.T, orch *EvaluationOrchestrator) (*EvaluationSuite, string) {
	t.Helper()
	var out bytes.Buffer
	orch.config = setBasicConfig()
	orch.config.Logger = hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Error})
	if err := orch.AddEvaluationSuite("primary", nil, map[string][]gemara.AssessmentStep{"P-1.T01": {step_Pass}}); err != nil {
		t.Fatalf("AddEvaluationSuite: %v", err)
	}
	suite := orch.possibleSuites[0]
	orch.resolveImports(suite)
	return suite, out.String()
}

// Controls imported from a catalog the plugin didn't load are named at error
// level, so a user on the default log level sees them.
func TestResolveImports_LogsControlsFromAnUnloadedCatalogAtError(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	delete(orch.referenceCatalogs, "imported")

	_, log := resolveWithErrorLog(t, orch)

	for _, want := range []string{"[ERROR]", "will not be evaluated", "I-1", "imported"} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
}

// A control the import names but the loaded catalog doesn't have is named too;
// the controls that do resolve are still imported.
func TestResolveImports_LogsAControlMissingFromALoadedCatalogAtError(t *testing.T) {
	orch := orchestratorWithImportingCatalog()
	primary := orch.referenceCatalogs["primary"]
	primary.Imports[0].Entries = append(primary.Imports[0].Entries, gemara.ArtifactMapping{ReferenceId: "I-9"})

	suite, log := resolveWithErrorLog(t, orch)

	if !strings.Contains(log, "[ERROR]") || !strings.Contains(log, "I-9") {
		t.Errorf("log does not name the missing control I-9 at error level:\n%s", log)
	}
	if strings.Contains(log, "I-1") {
		t.Errorf("log names I-1, which was imported:\n%s", log)
	}
	found := false
	for _, c := range suite.catalog.Controls {
		found = found || c.Id == "I-1"
	}
	if !found {
		t.Errorf("I-1 was not imported; controls = %v", suite.catalog.Controls)
	}
}

// An import that resolves completely logs nothing at error level.
func TestResolveImports_CompleteImportLogsNothing(t *testing.T) {
	_, log := resolveWithErrorLog(t, orchestratorWithImportingCatalog())
	if log != "" {
		t.Errorf("expected no error-level log, got:\n%s", log)
	}
}
