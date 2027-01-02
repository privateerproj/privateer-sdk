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
		{"b", "b", "", "b"},
		{"ns/c", "ns/c@v1", "", "ns/c@v1"},
		{"ns/a", "", catalogAmbiguous, "ns/a@v1,ns/a@v2"},
		{"nope", "", catalogNotFound, ""},
		{"c", "ns/c@v1", catalogDuplicate, "ns/c@v1"},
		{"ns/a@v2", "ns/a@v2", "", "ns/a@v2"},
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

// An entry that matches several suites is a duplicate when other entries plan
// all of them, whichever order they come in.
func TestResolveCatalogs_AmbiguousButPlanned(t *testing.T) {
	for _, requested := range [][]string{
		{"ns/a", "ns/a@v1", "ns/a@v2"},
		{"ns/a@v1", "ns/a", "ns/a@v2"},
	} {
		o, _ := resolveFixture(t, requested...)
		planned, _, err := o.planSuites()
		if err != nil || len(planned) != 2 {
			t.Errorf("%v: planned %d suites, err %v; want 2", requested, len(planned), err)
		}
		resolved, _ := o.resolveCatalogs()
		i := slices.Index(requested, "ns/a")
		if r := resolved[i]; r.problem != catalogDuplicate || len(r.matched) != 2 {
			t.Errorf("%v: ns/a resolved to %+v, want a duplicate of both", requested, r)
		}
	}
}

// planSuites plans the suites resolveCatalogs resolves, in order, and logs
// each entry it skips.
func TestPlanSuites_FromResolveCatalogs(t *testing.T) {
	o, log := resolveFixture(t, "ns/a@v1", "nope", "b", "b")
	planned, _, err := o.planSuites()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range planned {
		ids = append(ids, s.CatalogId)
	}
	if want := []string{"ns/a@v1", "b"}; !slices.Equal(ids, want) {
		t.Errorf("planned = %v, want %v", ids, want)
	}
	for _, want := range []string{
		"requested catalog was not evaluated: it did not match any available suite: requested=nope",
		"requested catalog names a suite that already ran under another entry; skipping: requested=b suite=b",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log is missing %q:\n%s", want, log.String())
		}
	}
}

// An ambiguous entry stops the run, and Plan gives the same error.
func TestPlanSuites_Ambiguous(t *testing.T) {
	o, _ := resolveFixture(t, "ns/a@v1", "ns/a", "b")
	planned, _, err := o.planSuites()
	if err == nil || planned != nil || !strings.Contains(err.Error(), `"ns/a" is ambiguous`) {
		t.Errorf("planned %v, err %v; want the ambiguous entry to stop the run", planned, err)
	}
}
