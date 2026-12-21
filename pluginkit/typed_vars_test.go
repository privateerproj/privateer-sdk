package pluginkit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

// typedVarConfigs is one run config in each format viper reads, requiring at
// least 2 reviewers and turning strict mode on for target svc.
var typedVarConfigs = map[string]string{
	"config.yaml": `
targets:
  svc:
    plugin: p
    policy: {catalogs: [cat], applicability: [tlp-green]}
    vars: {min_reviewers: 2, strict: true}
`,
	"config.json": `{"targets": {"svc": {"plugin": "p",
  "policy": {"catalogs": ["cat"], "applicability": ["tlp-green"]},
  "vars": {"min_reviewers": 2, "strict": true}}}}`,
	"config.toml": `
[targets.svc]
plugin = "p"
[targets.svc.policy]
catalogs = ["cat"]
applicability = ["tlp-green"]
[targets.svc.vars]
min_reviewers = 2
strict = true
`,
}

// reviewStep is a compliance check that depends on typed vars: a repository
// with one reviewer fails when the config requires two. With the vars read as
// zero and false, the check would pass.
func reviewStep(payload interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
	cfg := payload.(*config.Config)
	const reviewers = 1
	if cfg.GetBool("strict") && reviewers < cfg.GetInt("min_reviewers") {
		return gemara.Failed, "1 reviewer is fewer than the required minimum", gemara.High
	}
	return gemara.Passed, "enough reviewers", gemara.High
}

// TestMobilize_TypedVarsFromEveryConfigFormat runs a step that reads an int
// and a bool var through Mobilize, with the config read from a file the way
// a plugin reads the one pvtr passes it, and checks the verdict is the same
// for every format.
func TestMobilize_TypedVarsFromEveryConfigFormat(t *testing.T) {
	for name, body := range typedVarConfigs {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			viper.SetConfigFile(path)
			if err := viper.ReadInConfig(); err != nil {
				t.Fatal(err)
			}
			viper.Set("service", "svc")
			viper.Set("write", false)

			cat := getTestCatalogWithID("cat")
			o := &EvaluationOrchestrator{PluginName: "test-plugin"}
			o.AddLoader(func(cfg *config.Config) (any, error) { return cfg, nil })
			o.possibleSuites = []*EvaluationSuite{{CatalogId: "cat", catalog: cat, source: cat,
				steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {reviewStep}}}}
			err := o.Mobilize()
			if err != nil {
				t.Fatalf("Mobilize: %v", err)
			}
			if got := o.Evaluation_Suites[0].Result; got != gemara.Failed {
				t.Errorf("suite result = %v, want Failed: min_reviewers = %d and strict = %v were read from %s",
					got, o.config.GetInt("min_reviewers"), o.config.GetBool("strict"), name)
			}
			if code := ExitCodeFor(o, err); code != shared.TestFail {
				t.Errorf("exit code = %d, want TestFail (%d)", code, shared.TestFail)
			}
		})
	}
}
