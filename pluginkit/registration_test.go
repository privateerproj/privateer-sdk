package pluginkit_test

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// registrationCatalog is a catalog with one control and one requirement, named
// <id>.C1 and <id>.C1.1.
func registrationCatalog(id string) []byte {
	return []byte(`metadata:
  id: ` + id + `
  author: {id: test, name: test, type: Software}
title: ` + id + `
controls:
  - id: ` + id + `.C1
    title: Control
    objective: o
    assessment-requirements:
      - {id: ` + id + `.C1.1, text: t, applicability: [all]}
`)
}

// newRegistrationRun configures a run that asks for the given catalogs and
// writes nothing, and returns an orchestrator that has those of loaded.
func newRegistrationRun(t *testing.T, requested []string, loaded ...string) *pluginkit.EvaluationOrchestrator {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("service", "repo")
	viper.Set("write", false)
	viper.Set("loglevel", "off")
	viper.Set("targets.repo.policy.catalogs", requested)
	viper.Set("targets.repo.policy.applicability", []string{"all"})

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner"}
	if len(loaded) > 0 {
		files := fstest.MapFS{}
		for _, id := range loaded {
			files["data/"+id+".yaml"] = &fstest.MapFile{Data: registrationCatalog(id)}
		}
		if err := orchestrator.AddReferenceCatalogs("data", files); err != nil {
			t.Fatalf("AddReferenceCatalogs: %v", err)
		}
	}
	return orchestrator
}

type repository struct{ Name string }

// repositoryStep is a plugin's own named step type, which the typed helpers
// accept without conversion.
type repositoryStep func(repository) (gemara.Result, string, gemara.ConfidenceLevel)

func checkRepositoryName(r repository) (gemara.Result, string, gemara.ConfidenceLevel) {
	return gemara.Passed, "checked " + r.Name, gemara.High
}

func repositorySteps(ids ...string) map[string][]repositoryStep {
	steps := map[string][]repositoryStep{}
	for _, id := range ids {
		steps[id+".C1.1"] = []repositoryStep{checkRepositoryName}
	}
	return steps
}

// loading returns a loader for payload. Do not use it for two loaders that must
// stay distinct: because of #524, Mobilize treats them as one.
func loading(payload any, calls *int) pluginkit.DataLoader {
	return func(*config.Config) (any, error) {
		if calls != nil {
			*calls++
		}
		return payload, nil
	}
}

// assessments returns the one assessment of each suite that ran, by catalog.
func assessments(t *testing.T, orchestrator *pluginkit.EvaluationOrchestrator) map[string]*gemara.AssessmentLog {
	t.Helper()
	got := map[string]*gemara.AssessmentLog{}
	for _, suite := range orchestrator.Evaluation_Suites {
		evaluations := suite.EvaluationLog.Evaluations
		if len(evaluations) != 1 || len(evaluations[0].AssessmentLogs) != 1 {
			t.Fatalf("suite %s: want one assessment, got %+v", suite.CatalogId, evaluations)
		}
		got[suite.CatalogId] = evaluations[0].AssessmentLogs[0]
	}
	return got
}

func TestAddEvaluationSuiteTyped(t *testing.T) {
	for name, tc := range map[string]struct {
		payload any
		result  gemara.Result
		message string
	}{
		"the step's payload type": {payload: repository{Name: "api"}, result: gemara.Passed, message: "checked api"},
		// A loader returning another type is a plugin bug, which must not pass.
		"another payload type": {payload: "api", result: gemara.Unknown, message: "expected pluginkit_test.repository, got string"},
	} {
		t.Run(name, func(t *testing.T) {
			orchestrator := newRegistrationRun(t, []string{"one"}, "one")
			orchestrator.AddLoader(loading(tc.payload, nil))
			if err := pluginkit.AddEvaluationSuiteTyped(orchestrator, "one", nil, repositorySteps("one")); err != nil {
				t.Fatalf("AddEvaluationSuiteTyped: %v", err)
			}
			if err := orchestrator.Mobilize(); err != nil {
				t.Fatalf("Mobilize: %v", err)
			}

			assessment := assessments(t, orchestrator)["one"]
			if assessment.Result != tc.result || assessment.Message != tc.message {
				t.Errorf("got %s %q, want %s %q", assessment.Result, assessment.Message, tc.result, tc.message)
			}
			// The written results name the plugin's function, not the adapter.
			if len(assessment.Steps) != 1 || !strings.HasSuffix(assessment.Steps[0].String(), "checkRepositoryName") {
				t.Errorf("steps = %v, want checkRepositoryName", assessment.Steps)
			}
		})
	}
}

func TestAddEvaluationSuiteTyped_SuiteLoaderReplacesTheShared(t *testing.T) {
	orchestrator := newRegistrationRun(t, []string{"one"}, "one")
	shared := 0
	orchestrator.AddLoader(loading(repository{Name: "shared"}, &shared))
	own := func(*config.Config) (any, error) { return repository{Name: "own"}, nil }
	if err := pluginkit.AddEvaluationSuiteTyped(orchestrator, "one", own, repositorySteps("one")); err != nil {
		t.Fatalf("AddEvaluationSuiteTyped: %v", err)
	}
	if err := orchestrator.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}

	if got := assessments(t, orchestrator)["one"].Message; got != "checked own" {
		t.Errorf("message = %q, want the suite loader's payload", got)
	}
	if shared != 1 {
		t.Errorf("the shared loader ran %d times, want once", shared)
	}
}

func TestAddEvaluationSuiteTypedForAllCatalogs(t *testing.T) {
	orchestrator := newRegistrationRun(t, []string{"one", "two"}, "one", "two")
	calls := 0
	orchestrator.AddLoader(loading(repository{Name: "api"}, &calls))
	if err := pluginkit.AddEvaluationSuiteTypedForAllCatalogs(orchestrator, nil, repositorySteps("one", "two")); err != nil {
		t.Fatalf("AddEvaluationSuiteTypedForAllCatalogs: %v", err)
	}
	if err := orchestrator.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}

	got := assessments(t, orchestrator)
	for _, id := range []string{"one", "two"} {
		if assessment := got[id]; assessment == nil || assessment.Result != gemara.Passed {
			t.Errorf("catalog %s: %+v", id, assessment)
		}
	}
	if calls != 1 {
		t.Errorf("the shared loader ran %d times, want once", calls)
	}
}

func TestAddEvaluationSuiteTypedForAllCatalogs_NoCatalogs(t *testing.T) {
	orchestrator := newRegistrationRun(t, []string{"one"})
	err := pluginkit.AddEvaluationSuiteTypedForAllCatalogs(orchestrator, nil, repositorySteps("one"))
	if err == nil || !strings.Contains(err.Error(), "no catalogs declared or loaded") {
		t.Errorf("err = %v", err)
	}
}

func TestAddReferenceCatalogs_Refusals(t *testing.T) {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	for name, tc := range map[string]struct {
		dir   string
		files fstest.MapFS
		want  string
	}{
		"no directory name": {files: fstest.MapFS{}, want: "data directory name cannot be empty"},
		"missing directory": {dir: "data", files: fstest.MapFS{}, want: "no contents found"},
		"no catalog id":     {dir: "data", files: fstest.MapFS{"data/c.yaml": file("title: nameless\n")}, want: "catalog id cannot be empty"},
		"the same id twice": {dir: "data", files: fstest.MapFS{
			"data/a.yaml": file(string(registrationCatalog("one"))),
			"data/b.yaml": file(string(registrationCatalog("one"))),
		}, want: "duplicate catalog id found: one"},
	} {
		t.Run(name, func(t *testing.T) {
			orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner"}
			err := orchestrator.AddReferenceCatalogs(tc.dir, tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAddEvaluationSuite_Refusals(t *testing.T) {
	orchestrator := newRegistrationRun(t, []string{"one"}, "one")
	empty := fstest.MapFS{"empty/e.yaml": {Data: []byte("metadata: {id: empty}\ntitle: empty\n")}}
	if err := orchestrator.AddReferenceCatalogs("empty", empty); err != nil {
		t.Fatalf("AddReferenceCatalogs: %v", err)
	}
	for name, tc := range map[string]struct{ id, want string }{
		"no id":                {want: "suite catalog id cannot be empty"},
		"unknown id":           {id: "two", want: "no reference catalog found with id 'two'"},
		"catalog with nothing": {id: "empty", want: "no controls provided"},
	} {
		err := pluginkit.AddEvaluationSuiteTyped(orchestrator, tc.id, nil, repositorySteps("one"))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// policy.catalogs decides what runs: each suite it names, once, in its order.
func TestMobilize_CatalogSelection(t *testing.T) {
	for name, tc := range map[string]struct {
		requested, ran, notRun []string
	}{
		"in the order asked":      {requested: []string{"two", "one"}, ran: []string{"two", "one"}},
		"only what was asked":     {requested: []string{"two"}, ran: []string{"two"}},
		"a repeated entry":        {requested: []string{"one", "one"}, ran: []string{"one"}},
		"an unknown entry beside": {requested: []string{"nope", "one"}, ran: []string{"one"}, notRun: []string{"nope"}},
	} {
		t.Run(name, func(t *testing.T) {
			orchestrator := newRegistrationRun(t, tc.requested, "one", "two")
			orchestrator.AddLoader(loading(repository{}, nil))
			if err := pluginkit.AddEvaluationSuiteTypedForAllCatalogs(orchestrator, nil, repositorySteps("one", "two")); err != nil {
				t.Fatalf("register: %v", err)
			}
			if err := orchestrator.Mobilize(); err != nil {
				t.Fatalf("Mobilize: %v", err)
			}
			// An entry that matched nothing is recorded as Not Run, after the
			// suites that ran.
			var ran, notRun []string
			for _, suite := range orchestrator.Evaluation_Suites {
				if suite.Result == gemara.NotRun {
					notRun = append(notRun, suite.CatalogId)
					continue
				}
				ran = append(ran, suite.CatalogId)
			}
			if !slices.Equal(ran, tc.ran) {
				t.Errorf("ran %v, want %v", ran, tc.ran)
			}
			if !slices.Equal(notRun, tc.notRun) {
				t.Errorf("not run %v, want %v", notRun, tc.notRun)
			}
		})
	}
}
