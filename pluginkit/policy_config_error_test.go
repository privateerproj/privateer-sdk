package pluginkit

import (
	"errors"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/shared"
)

// A typo in policy.catalogs or policy.applicability is the user's config
// mistake, so the error should not call it a plugin development error. It
// still wraps ErrDevBug, which keeps the exit code at BadUsage.
func TestPolicyTyposAreNotReportedAsPluginDevelopmentErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"catalog typo (mob60)", NO_MATCHING_CATALOGS([]string{"tour-smaple"}, []string{"tour-sample"}, "mob60")},
		{"applicability typo (mob22)", UNKNOWN_APPLICABILITY("tour-sample", []string{"maturity-l"}, []string{"maturity-1"}, "mob22")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.err.Error(), "plugin development error") {
				t.Errorf("policy config error is reported as a plugin development error: %v", tc.err)
			}
			if !errors.Is(tc.err, ErrDevBug) {
				t.Errorf("error no longer wraps ErrDevBug: %v", tc.err)
			}
			if got := ExitCodeFor(nil, tc.err); got != shared.BadUsage {
				t.Errorf("exit code = %d, want BadUsage (%d)", got, shared.BadUsage)
			}
		})
	}

	// Errors that really are the plugin's fault keep their label.
	if err := NO_EVALUATION_SUITES("mob50"); !strings.Contains(err.Error(), "plugin development error") {
		t.Errorf("NO_EVALUATION_SUITES lost the plugin development error label: %v", err)
	}
}
