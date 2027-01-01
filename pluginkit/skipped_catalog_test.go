package pluginkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

// mobilizeCatalogs runs a plugin that declares acme/access@v1, acme/network@v1
// and acme/network@v2 against the given policy.catalogs, and returns the exit
// code, the ids of the suites that ran, what was logged at the default level,
// and the error.
func mobilizeCatalogs(t *testing.T, requested ...string) (code int, ran []string, log string, err error) {
	t.Helper()
	dir := t.TempDir()
	coordinates := []CatalogCoordinate{
		{"acme", "access", "v1"},
		{"acme", "network", "v1"},
		{"acme", "network", "v2"},
	}
	orch := &EvaluationOrchestrator{PluginName: "p"}
	for _, c := range coordinates {
		cachedCatalog(t, dir, c)
		if err := orch.AddCatalogs(c.String()); err != nil {
			t.Fatal(err)
		}
	}
	catalogTestConfig(t, dir, requested)
	var out bytes.Buffer
	cfg := config.NewConfig(nil)
	cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Error})
	orch.config = &cfg

	steps := map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step_Pass}}
	if err := orch.AddEvaluationSuiteForAllCatalogs(nil, steps); err != nil {
		t.Fatal(err)
	}
	err = orch.Mobilize()
	for _, s := range orch.Evaluation_Suites {
		ran = append(ran, s.CatalogId)
	}
	return ExitCodeFor(orch, err), ran, out.String(), err
}

// A bare coordinate that fits two declared versions evaluates neither, so the
// run must not pass on the strength of the other requested catalog.
func TestMobilize_AmbiguousCatalogFailsTheRun(t *testing.T) {
	for _, ambiguous := range []string{"acme/network", "network"} {
		for _, requested := range [][]string{
			{"acme/access@v1", ambiguous},
			{ambiguous, "acme/access@v1"},
			{ambiguous},
			{"acme/network@v1", ambiguous},
			{ambiguous, "acme/network@v2"},
		} {
			t.Run(strings.Join(requested, ","), func(t *testing.T) {
				code, ran, _, err := mobilizeCatalogs(t, requested...)
				if code != shared.BadUsage {
					t.Errorf("exit code = %d, want BadUsage (%d); ran %v", code, shared.BadUsage, ran)
				}
				if len(ran) != 0 {
					t.Errorf("ran %v, want nothing evaluated", ran)
				}
				if err == nil {
					t.Fatal("want an error naming the ambiguous catalog")
				}
				for _, want := range []string{`"` + ambiguous + `" is ambiguous`, "acme/network@v1", "acme/network@v2"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %q", err, want)
					}
				}
			})
		}
	}
}

// A policy may be shared by targets whose plugins have different catalogs, so
// an entry this plugin does not have is skipped, but never silently: at the
// default log level the user has to see which catalog was not evaluated.
func TestMobilize_UnmatchedCatalogIsReported(t *testing.T) {
	code, ran, log, err := mobilizeCatalogs(t, "acme/access@v1", "acme/netwrok@v2")
	if err != nil || code != shared.TestPass {
		t.Fatalf("code = %d, err = %v; want the matched catalog to run", code, err)
	}
	if len(ran) != 1 || ran[0] != "acme/access@v1" {
		t.Errorf("ran %v, want just acme/access@v1", ran)
	}
	for _, want := range []string{"[ERROR]", "was not evaluated", "acme/netwrok@v2"} {
		if !strings.Contains(log, want) {
			t.Errorf("log at the default level does not contain %q:\n%s", want, log)
		}
	}
}

// Naming one version of a catalog that has two is not ambiguous.
func TestMobilize_FullCoordinateIsNotAmbiguous(t *testing.T) {
	code, ran, log, err := mobilizeCatalogs(t, "acme/access@v1", "acme/network@v2")
	if err != nil || code != shared.TestPass || strings.Join(ran, ",") != "acme/access@v1,acme/network@v2" {
		t.Errorf("code = %d, err = %v, ran = %v; want both catalogs evaluated", code, err, ran)
	}
	if log != "" {
		t.Errorf("unexpected log: %s", log)
	}
}

// A bare coordinate skips nothing when other entries name every version it
// fits, wherever it stands in the list.
func TestMobilize_CoveredAmbiguousCatalogRuns(t *testing.T) {
	for _, requested := range [][]string{
		{"acme/network@v1", "acme/network@v2", "acme/network"},
		{"acme/network", "acme/network@v1", "acme/network@v2"},
		{"acme/network@v1", "network", "acme/network@v2"},
	} {
		t.Run(strings.Join(requested, ","), func(t *testing.T) {
			code, ran, _, err := mobilizeCatalogs(t, requested...)
			if err != nil || code != shared.TestPass || strings.Join(ran, ",") != "acme/network@v1,acme/network@v2" {
				t.Errorf("code = %d, err = %v, ran = %v; want both versions evaluated once", code, err, ran)
			}
		})
	}
}
