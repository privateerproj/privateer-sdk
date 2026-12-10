package command

import "testing"

// TestRun_PluginProcessTypedVars runs a real plugin process whose step reads
// an int and a bool var. pvtr hands the plugin a JSON config here, where a
// number is a float64, and the environment hands it strings; the step must
// read them as the numbers and booleans they are. Read as 0 and false, the
// check would pass.
func TestRun_PluginProcessTypedVars(t *testing.T) {
	for _, tc := range []struct {
		name   string
		vars   map[string]any
		env    []string
		code   int
		result string
	}{
		{
			name:   "vars in the JSON config",
			vars:   map[string]any{"outcome": "reviewers", "min_reviewers": 2, "strict": true},
			code:   TestFail,
			result: "Failed",
		},
		{
			name:   "vars only in the environment",
			vars:   map[string]any{"outcome": "reviewers"},
			env:    []string{"PVTR_TARGETS_SVC_VARS_MIN_REVIEWERS=2", "PVTR_VARS_STRICT=true"},
			code:   TestFail,
			result: "Failed",
		},
		{
			name:   "an environment override of the JSON config",
			vars:   map[string]any{"outcome": "reviewers", "min_reviewers": 2, "strict": true},
			env:    []string{"PVTR_TARGETS_SVC_VARS_MIN_REVIEWERS=1"},
			code:   TestPass,
			result: "Passed",
		},
		{
			name:   "strict off in the JSON config",
			vars:   map[string]any{"outcome": "reviewers", "min_reviewers": 2, "strict": false},
			code:   TestPass,
			result: "Passed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: tc.vars, env: tc.env})
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}
			if got := r.result("svc"); got != tc.result {
				t.Errorf("PROC.C01.TR01 = %q, want %q", got, tc.result)
			}
		})
	}
}
