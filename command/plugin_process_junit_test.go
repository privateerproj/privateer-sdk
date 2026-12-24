package command

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// junitReport is the part of a JUnit report this test reads. It is declared
// here, apart from pluginkit's own types, so it checks the XML a CI system
// would read rather than round tripping pluginkit's structs.
type junitReport struct {
	XMLName  xml.Name `xml:"testsuites"`
	Tests    int      `xml:"tests,attr"`
	Failures int      `xml:"failures,attr"`
	Errors   int      `xml:"errors,attr"`
	Suites   []struct {
		Name  string `xml:"name,attr"`
		Cases []struct {
			Name      string    `xml:"name,attr"`
			Classname string    `xml:"classname,attr"`
			Failure   *struct{} `xml:"failure"`
			Error     *struct{} `xml:"error"`
			Skipped   *struct{} `xml:"skipped"`
		} `xml:"testcase"`
	} `xml:"testsuite"`
}

// TestRun_PluginProcessJUnit runs a real plugin process with output junit,
// the way pvtr passes it, and reads the report the plugin writes.
func TestRun_PluginProcessJUnit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome string
		code    int
		element string
	}{
		{"passing step", "pass", TestPass, ""},
		{"failing step", "fail", TestFail, "failure"},
		{"step that needs review", "review", TestFail, "failure"},
		{"step with an unknown result", "other", TestFail, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome(tc.outcome)})
			// The last value of a repeated variable wins, so this overrides
			// the json output newProcessRun sets.
			r.setEnv("PVTR_OUTPUT=junit")
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}

			data, err := os.ReadFile(filepath.Join(r.results, "svc", "svc.xml"))
			if err != nil {
				t.Fatalf("no JUnit report: %v", err)
			}
			if _, err := os.Stat(filepath.Join(r.results, "svc", "svc.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a json report was written too: %v", err)
			}
			var report junitReport
			if err := xml.Unmarshal(data, &report); err != nil {
				t.Fatalf("report does not parse: %v\n%s", err, data)
			}
			if len(report.Suites) != 1 || report.Suites[0].Name != processCatalog || len(report.Suites[0].Cases) != 1 {
				t.Fatalf("want one suite for %s with one testcase:\n%s", processCatalog, data)
			}
			c := report.Suites[0].Cases[0]
			if c.Name != "PROC.C01.TR01" || c.Classname != "svc.PROC.C01" {
				t.Errorf("testcase is %s / %s, want svc.PROC.C01 / PROC.C01.TR01", c.Classname, c.Name)
			}
			got := ""
			switch {
			case c.Failure != nil:
				got = "failure"
			case c.Error != nil:
				got = "error"
			case c.Skipped != nil:
				got = "skipped"
			}
			if got != tc.element {
				t.Errorf("testcase outcome = %q, want %q:\n%s", got, tc.element, data)
			}
			// CI fails on a red report; it must be red exactly when the run
			// exits TestFail.
			if red := report.Failures+report.Errors > 0; red != (tc.code == TestFail) {
				t.Errorf("failures+errors = %d for exit %d:\n%s", report.Failures+report.Errors, tc.code, data)
			}
		})
	}
}
