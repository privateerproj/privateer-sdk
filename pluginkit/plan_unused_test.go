package pluginkit

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"
)

func TestPlan_UnusedApplicability(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured []string
		want       []string
	}{
		{"all used", []string{"tlp-green", "tlp-amber"}, nil},
		{"a typo", []string{"tlp-green", "tlp_green"}, []string{"tlp_green"}},
		{"repeated", []string{"tlp-green", "x", "x", "y"}, []string{"x", "y"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := planFixture(t, []string{"cat-a"}, tc.configured).Plan()
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.UnusedApplicability, tc.want) {
				t.Errorf("unused = %v, want %v", p.UnusedApplicability, tc.want)
			}
		})
	}
}

// The plan's unused values are the ones the run warns about.
func TestPlan_UnusedApplicabilityMatchesRunWarning(t *testing.T) {
	var log strings.Builder
	o := planFixture(t, []string{"cat-a"}, []string{"tlp-green", "tlp_green", "zz"})
	o.config.Logger = hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Warn})
	if err := o.checkApplicability(o.possibleSuites[:1]); err != nil {
		t.Fatal(err)
	}
	p, err := planFixture(t, []string{"cat-a"}, []string{"tlp-green", "tlp_green", "zz"}).Plan()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), `unused=["tlp_green", "zz"]`) || !slices.Equal(p.UnusedApplicability, []string{"tlp_green", "zz"}) {
		t.Errorf("run warned: %q\nplan says %v", log.String(), p.UnusedApplicability)
	}
}

// Requirements that list no applicability are invalid, not a reason to call
// every configured value unused.
func TestUnusedApplicability_NoValuesListed(t *testing.T) {
	suite := planCatalogSuite(nil)
	for i := range suite.catalog.Controls {
		for j := range suite.catalog.Controls[i].AssessmentRequirements {
			suite.catalog.Controls[i].AssessmentRequirements[j].Applicability = nil
		}
	}
	if got := unusedApplicability([]*EvaluationSuite{suite}, []string{"a"}); got != nil {
		t.Errorf("unused = %v", got)
	}
}
