package pluginkit

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// samplePlan has a catalog with one requirement of each status, a catalog
// that would not be evaluated, and two skipped catalogs.
func samplePlan() Plan {
	return Plan{
		Plugin: "scanner", PluginVersion: "1.2.3", Target: "my-repo",
		Applicability: []string{"maturity-1"}, Requested: []string{"osps", "broken", "nope", "ns/a"},
		Available: []string{"ns/osps@v1", "broken", "ns/a@v1", "ns/a@v2"},
		Catalogs: []CatalogPlan{
			{Catalog: "ns/osps@v1", Requested: "osps", Requirements: []RequirementPlan{
				{Control: "AC-01", Requirement: "AC-01.01", Status: PlanInvalid, Reason: "control has no objective"},
				{Control: "AC-02", Requirement: "AC-02.01", Status: PlanNotApplicable, Reason: "applies to maturity-2; the run requests maturity-1"},
				{Control: "AC-01", Requirement: "AC-01.02", Status: PlanRuns, Steps: []string{"checkMFA", "checkSSO"}},
				{Control: "AC-03", Requirement: "AC-03.01", Status: PlanNoSteps, Reason: "the plugin has no steps for this requirement"},
			}},
			{Catalog: "broken", Requested: "broken", Error: "no requirements\nin catalog"},
		},
		Skipped: []SkippedCatalog{
			{Requested: "nope", Reason: catalogNotFound},
			{Requested: "ns/a", Reason: catalogAmbiguous, Matches: []string{"ns/a@v1", "ns/a@v2"}},
		},
	}
}

func TestWritePlanText(t *testing.T) {
	var buf bytes.Buffer
	if err := WritePlanText(&buf, samplePlan()); err != nil {
		t.Fatal(err)
	}
	want := `Plan for my-repo with scanner 1.2.3
Applicability: maturity-1
Requested catalogs: osps, broken, nope, ns/a

ns/osps@v1 (requested as osps): 1 runs, 1 not applicable, 1 no steps, 1 invalid
  runs            AC-01  AC-01.02  checkMFA, checkSSO
  not applicable  AC-02  AC-02.01  applies to maturity-2; the run requests maturity-1
  no steps        AC-03  AC-03.01  the plugin has no steps for this requirement
  invalid         AC-01  AC-01.01  control has no objective

broken: not evaluated: no requirements in catalog

Skipped catalogs:
  nope  not found (available: ns/osps@v1, broken, ns/a@v1, ns/a@v2)
  ns/a  ambiguous (ns/a@v1, ns/a@v2)
`
	if buf.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestWritePlanText_RunWouldStop(t *testing.T) {
	p := Plan{Plugin: "scanner", Target: "my-repo", Error: "no requested catalogs\nmatched"}
	var buf bytes.Buffer
	if err := WritePlanText(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Plan for my-repo with scanner\n",
		"Applicability: nothing\n",
		"Requested catalogs: nothing\n",
		"\nThe run would stop before evaluating anything: no requested catalogs matched\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Skipped catalogs") {
		t.Errorf("an empty skipped section is printed:\n%s", out)
	}
}

func TestWritePlanText_EmptyNames(t *testing.T) {
	var buf bytes.Buffer
	p := Plan{Catalogs: []CatalogPlan{{Catalog: "c", Requirements: []RequirementPlan{{Status: PlanRuns}}}}}
	if err := WritePlanText(&buf, p); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), "Plan for - with -\n") || !strings.Contains(buf.String(), "  runs  -  -") {
		t.Errorf("empty names are not shown as -:\n%s", buf.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWritePlanText_WriteError(t *testing.T) {
	if err := WritePlanText(failingWriter{}, samplePlan()); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v", err)
	}
}

func TestWritePlanText_UnusedApplicability(t *testing.T) {
	p := samplePlan()
	p.Applicability = []string{"maturity-1", "maturity_2", "x"}
	p.UnusedApplicability = []string{"maturity_2", "x"}
	var buf bytes.Buffer
	if err := WritePlanText(&buf, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Applicability: maturity-1, maturity_2, x (no requirement uses maturity_2, x)\n") {
		t.Errorf("text:\n%s", buf.String())
	}
}
