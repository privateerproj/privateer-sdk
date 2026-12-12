package pluginkit

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/config"
)

// resolveFixture is an orchestrator offering suites for catalogs a@v1, a@v2
// (two versions of one catalog), b and c, with policy.catalogs set to
// requested.
func resolveFixture(t *testing.T, requested ...string) (*EvaluationOrchestrator, *strings.Builder) {
	t.Helper()
	var log strings.Builder
	cfg := &config.Config{Logger: hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Warn})}
	cfg.Policy.ControlCatalogs = requested
	o := &EvaluationOrchestrator{config: cfg}
	for _, id := range []string{"ns/a@v1", "ns/a@v2", "b", "ns/c@v1"} {
		cat := getTestCatalogWithID(strings.SplitN(strings.TrimPrefix(id, "ns/"), "@", 2)[0])
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat})
	}
	return o, &log
}

func TestResolveCatalogs(t *testing.T) {
	o, _ := resolveFixture(t, "b", "ns/c", "ns/a", "nope", "c", "ns/a@v2")
	resolved, available := o.resolveCatalogs()
	if want := []string{"ns/a@v1", "ns/a@v2", "b", "ns/c@v1"}; !slices.Equal(available, want) {
		t.Errorf("available = %v, want %v", available, want)
	}
	type got struct{ requested, suite, problem, matched string }
	var gots []got
	for _, r := range resolved {
		g := got{requested: r.requested, problem: r.problem, matched: strings.Join(r.matched, ",")}
		if r.suite != nil {
			g.suite = r.suite.CatalogId
		}
		gots = append(gots, g)
	}
	want := []got{
		{"b", "b", "", ""},
		{"ns/c", "ns/c@v1", "", ""},
		{"ns/a", "", catalogAmbiguous, "ns/a@v1,ns/a@v2"},
		{"nope", "", catalogNotFound, ""},
		{"c", "ns/c@v1", catalogDuplicate, ""},
		{"ns/a@v2", "ns/a@v2", "", ""},
	}
	if !slices.Equal(gots, want) {
		t.Errorf("resolved:\n got %v\nwant %v", gots, want)
	}
}

func TestResolveCatalogs_NothingRequested(t *testing.T) {
	o, _ := resolveFixture(t)
	resolved, available := o.resolveCatalogs()
	if len(resolved) != 0 || len(available) != 4 {
		t.Errorf("resolved %v, available %v", resolved, available)
	}
}

// planSuites plans the suites resolveCatalogs resolves, in order, and logs a
// warning for each entry it skips, as before the refactor.
func TestPlanSuites_FromResolveCatalogs(t *testing.T) {
	o, log := resolveFixture(t, "ns/a@v1", "nope", "ns/a", "b", "b")
	planned, _ := o.planSuites()
	var ids []string
	for _, s := range planned {
		ids = append(ids, s.CatalogId)
	}
	if want := []string{"ns/a@v1", "b"}; !slices.Equal(ids, want) {
		t.Errorf("planned = %v, want %v", ids, want)
	}
	for _, want := range []string{
		"requested catalog did not match any available suite: requested=nope",
		"requested catalog is ambiguous; name the full <namespace>/<id>@<version> coordinate: requested=ns/a",
		"requested catalog names a suite that already ran under another entry; skipping: requested=b suite=b",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log is missing %q:\n%s", want, log.String())
		}
	}
}
