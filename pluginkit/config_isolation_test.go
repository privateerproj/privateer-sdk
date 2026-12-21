package pluginkit

import (
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
)

// tokenStep passes only when the target has a token var of its own.
func tokenStep(payload interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
	if token := payload.(*config.Config).GetString("token"); token != "" {
		return gemara.Passed, "token " + token, gemara.High
	}
	return gemara.Failed, "no token", gemara.High
}

// TestMobilize_EachTargetGetsOnlyItsOwnVars runs a plugin for two targets in
// one process, as a plugin's own tests do. The second target sets no token,
// so its step must fail: it must not see the first target's token.
func TestMobilize_EachTargetGetsOnlyItsOwnVars(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(`
write: false
vars: {org: acme}
targets:
  alpha:
    plugin: p
    policy: {catalogs: [cat], applicability: [tlp-green]}
    vars: {token: alpha-secret}
  beta:
    plugin: p
    policy: {catalogs: [cat], applicability: [tlp-green]}
    vars: {}
`)); err != nil {
		t.Fatal(err)
	}

	run := func(target string) (*EvaluationOrchestrator, string) {
		viper.Set("service", target)
		cat := getTestCatalogWithID("cat")
		o := &EvaluationOrchestrator{PluginName: "test-plugin"}
		o.AddLoader(func(cfg *config.Config) (any, error) { return cfg, nil })
		o.possibleSuites = []*EvaluationSuite{{CatalogId: "cat", catalog: cat, source: cat,
			steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {tokenStep}}}}
		if err := o.Mobilize(); err != nil {
			t.Fatalf("Mobilize %s: %v", target, err)
		}
		return o, o.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[0].Message
	}

	alpha, alphaMsg := run("alpha")
	if got := alpha.Evaluation_Suites[0].Result; got != gemara.Passed || alphaMsg != "token alpha-secret" {
		t.Fatalf("alpha = %v (%s), want Passed with its token", got, alphaMsg)
	}
	beta, betaMsg := run("beta")
	if got := beta.Evaluation_Suites[0].Result; got != gemara.Failed {
		t.Errorf("beta = %v (%s), want Failed: beta sets no token", got, betaMsg)
	}
	if alpha.config.GetString("token") != "alpha-secret" {
		t.Errorf("running beta changed alpha's config: token = %q", alpha.config.GetString("token"))
	}
}
