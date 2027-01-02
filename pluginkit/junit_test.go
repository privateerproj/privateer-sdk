package pluginkit

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/shared"
)

// allResults is every gemara result.
var allResults = []gemara.Result{gemara.NotRun, gemara.Passed, gemara.Failed, gemara.NeedsReview, gemara.NotApplicable, gemara.Unknown}

// junitReq is one requirement in a JUnit fixture.
type junitReq struct {
	control, requirement string
	result               gemara.Result
	message              string
}

// junitFixture builds an orchestrator with one suite per catalog, each
// holding the given requirements, the way Mobilize leaves it.
func junitFixture(suites map[string][]junitReq, order ...string) *EvaluationOrchestrator {
	o := &EvaluationOrchestrator{ServiceName: "my-service", PluginName: "my-plugin", PluginVersion: "1.2.3"}
	for _, catalog := range order {
		suite := &EvaluationSuite{CatalogId: catalog}
		byControl := map[string]*gemara.ControlEvaluation{}
		for _, r := range suites[catalog] {
			eval, ok := byControl[r.control]
			if !ok {
				eval = &gemara.ControlEvaluation{Name: r.control + " name", Control: gemara.EntryMapping{ReferenceId: catalog, EntryId: r.control}}
				byControl[r.control] = eval
				suite.EvaluationLog.Evaluations = append(suite.EvaluationLog.Evaluations, eval)
			}
			eval.AssessmentLogs = append(eval.AssessmentLogs, &gemara.AssessmentLog{
				Requirement: gemara.EntryMapping{ReferenceId: catalog, EntryId: r.requirement},
				Result:      r.result,
				Message:     r.message,
			})
			eval.Result = gemara.UpdateAggregateResult(eval.Result, r.result)
			suite.Result = gemara.UpdateAggregateResult(suite.Result, r.result)
		}
		o.Evaluation_Suites = append(o.Evaluation_Suites, suite)
	}
	return o
}

// parseJUnit marshals o to JUnit and parses it back, failing the test when
// the output is not well formed XML.
func parseJUnit(t *testing.T, o *EvaluationOrchestrator) (junitTestSuites, string) {
	t.Helper()
	data, err := o.marshalJUnit()
	if err != nil {
		t.Fatalf("marshalJUnit: %v", err)
	}
	var parsed junitTestSuites
	if err := xml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("output is not well formed XML: %v\n%s", err, data)
	}
	return parsed, string(data)
}

func TestMarshalJUnit_ResultMapping(t *testing.T) {
	for _, tc := range []struct {
		result  gemara.Result
		element string // failure, error, skipped, or "" for a plain testcase
		typ     string
	}{
		{gemara.Passed, "", ""},
		{gemara.Failed, "failure", "Failed"},
		{gemara.NeedsReview, "failure", "Needs Review"},
		{gemara.Unknown, "error", "Unknown"},
		{gemara.NotApplicable, "skipped", ""},
		{gemara.NotRun, "skipped", ""},
	} {
		t.Run(tc.result.String(), func(t *testing.T) {
			o := junitFixture(map[string][]junitReq{"cat": {{"C01", "C01.TR01", tc.result, "the message"}}}, "cat")
			parsed, raw := parseJUnit(t, o)
			tcs := parsed.Suites[0].Cases
			if len(tcs) != 1 {
				t.Fatalf("got %d testcases:\n%s", len(tcs), raw)
			}
			c := tcs[0]
			got := ""
			switch {
			case c.Failure != nil:
				got = "failure"
				if c.Failure.Type != tc.typ || c.Failure.Message != "the message" {
					t.Errorf("failure = %+v", c.Failure)
				}
			case c.Error != nil:
				got = "error"
				if c.Error.Type != tc.typ || c.Error.Message != "the message" {
					t.Errorf("error = %+v", c.Error)
				}
			case c.Skipped != nil:
				got = "skipped"
				if c.Skipped.Message != "the message" {
					t.Errorf("skipped = %+v", c.Skipped)
				}
			}
			if got != tc.element {
				t.Errorf("%v is rendered as %q, want %q:\n%s", tc.result, got, tc.element, raw)
			}
			if (c.Failure != nil && c.Error != nil) || (c.Skipped != nil && (c.Failure != nil || c.Error != nil)) {
				t.Errorf("a testcase has more than one outcome:\n%s", raw)
			}
		})
	}
}

// A JUnit report must agree with the run's exit code: it shows a failure or
// an error exactly when ExitCodeFor reports TestFail. Each result runs
// through Mobilize, so the suite result is the one the SDK aggregates.
func TestMarshalJUnit_AgreesWithExitCode(t *testing.T) {
	for _, result := range allResults {
		t.Run(result.String(), func(t *testing.T) {
			cfg := setBasicConfig()
			cfg.Write = false
			cfg.Policy.ControlCatalogs = []string{"cat"}
			cat := getTestCatalogWithID("cat")
			step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
				return result, "step says " + result.String(), gemara.High
			}
			o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
				{CatalogId: "cat", catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step}}},
			}}
			err := o.Mobilize()
			if err != nil {
				t.Fatalf("Mobilize: %v", err)
			}
			parsed, raw := parseJUnit(t, o)
			red := parsed.Failures+parsed.Errors > 0
			failed := ExitCodeFor(o, err) == shared.TestFail
			if red != failed {
				t.Errorf("JUnit failures+errors = %d, but ExitCodeFor fails = %v (suite result %v):\n%s",
					parsed.Failures+parsed.Errors, failed, o.Evaluation_Suites[0].Result, raw)
			}
			if parsed.Tests != 1 {
				t.Errorf("tests = %d, want 1:\n%s", parsed.Tests, raw)
			}
		})
	}
}

// A suite that could not run has no requirement results, but it fails the
// run, so the report shows it as one red case named after the catalog.
func TestMarshalJUnit_SuiteThatCannotRun(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Policy.ControlCatalogs = []string{"cat"}
	// No steps: Evaluate fails before it assesses anything.
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat", catalog: getTestCatalogWithID("cat"), config: cfg},
	}}
	err := o.Mobilize()
	if err != nil {
		t.Fatalf("Mobilize: %v", err)
	}
	if code := ExitCodeFor(o, err); code != shared.TestFail {
		t.Fatalf("exit code = %d, want TestFail", code)
	}
	parsed, raw := parseJUnit(t, o)
	s := parsed.Suites[0]
	if parsed.Errors != 1 || s.Tests != 1 || s.Errors != 1 || len(s.Cases) != 1 {
		t.Fatalf("a suite that could not run is not red:\n%s", raw)
	}
	c := s.Cases[0]
	if c.Name != "cat" || c.Classname != "test-service.cat" || c.Error == nil || c.Error.Type != "Unknown" ||
		!strings.Contains(c.Error.Message, "catalog cat ended Unknown") {
		t.Errorf("testcase = %+v:\n%s", c, raw)
	}
}

// Only a suite whose result fails the run, and that has no red case of its
// own, gets the case named after the catalog.
func TestMarshalJUnit_SuiteCase(t *testing.T) {
	for _, tc := range []struct {
		result           gemara.Result
		reqs             []junitReq
		failures, errors int
		tests            int
	}{
		{result: gemara.Failed, failures: 1, tests: 1},
		{result: gemara.NeedsReview, failures: 1, tests: 1},
		{result: gemara.Unknown, errors: 1, tests: 1},
		{result: gemara.Passed},
		{result: gemara.NotRun},
		{result: gemara.NotApplicable},
		{result: gemara.Failed, reqs: []junitReq{{"C01", "C01.TR01", gemara.Failed, ""}}, failures: 1, tests: 1},
		{result: gemara.Unknown, reqs: []junitReq{{"C01", "C01.TR01", gemara.Passed, ""}}, errors: 1, tests: 2},
	} {
		t.Run(fmt.Sprintf("%v with %d cases", tc.result, len(tc.reqs)), func(t *testing.T) {
			o := junitFixture(map[string][]junitReq{"cat": tc.reqs}, "cat")
			o.Evaluation_Suites[0].Result = tc.result
			parsed, raw := parseJUnit(t, o)
			s := parsed.Suites[0]
			if s.Failures != tc.failures || s.Errors != tc.errors || s.Tests != tc.tests || len(s.Cases) != tc.tests {
				t.Errorf("failures, errors, tests = %d, %d, %d; want %d, %d, %d:\n%s",
					s.Failures, s.Errors, s.Tests, tc.failures, tc.errors, tc.tests, raw)
			}
		})
	}
}

func TestMarshalJUnit_Counts(t *testing.T) {
	var reqs []junitReq
	for i, r := range allResults {
		reqs = append(reqs, junitReq{"C0" + string(rune('1'+i%2)), "TR" + r.String(), r, ""})
	}
	o := junitFixture(map[string][]junitReq{
		"cat-a": reqs,
		"cat-b": {{"B01", "B01.TR01", gemara.Failed, ""}, {"B01", "B01.TR02", gemara.Passed, ""}},
		"cat-c": nil,
	}, "cat-a", "cat-b", "cat-c")
	parsed, raw := parseJUnit(t, o)

	want := []struct{ tests, failures, errors, skipped int }{
		{6, 2, 1, 2},
		{2, 1, 0, 0},
		{0, 0, 0, 0},
	}
	if len(parsed.Suites) != len(want) {
		t.Fatalf("got %d suites, want %d:\n%s", len(parsed.Suites), len(want), raw)
	}
	var total struct{ tests, failures, errors, skipped int }
	for i, s := range parsed.Suites {
		got := struct{ tests, failures, errors, skipped int }{s.Tests, s.Failures, s.Errors, s.Skipped}
		if got != want[i] {
			t.Errorf("suite %s counts = %+v, want %+v", s.Name, got, want[i])
		}
		// The attributes must match the testcases, since readers trust either.
		var f, e, sk int
		for _, c := range s.Cases {
			if c.Failure != nil {
				f++
			}
			if c.Error != nil {
				e++
			}
			if c.Skipped != nil {
				sk++
			}
		}
		if s.Tests != len(s.Cases) || s.Failures != f || s.Errors != e || s.Skipped != sk {
			t.Errorf("suite %s attributes do not match its testcases:\n%s", s.Name, raw)
		}
		total.tests += s.Tests
		total.failures += s.Failures
		total.errors += s.Errors
		total.skipped += s.Skipped
	}
	if parsed.Tests != total.tests || parsed.Failures != total.failures || parsed.Errors != total.errors {
		t.Errorf("root counts %d/%d/%d do not sum the suites %+v", parsed.Tests, parsed.Failures, parsed.Errors, total)
	}
	if parsed.Name != "my-service" {
		t.Errorf("testsuites name = %q, want the service", parsed.Name)
	}
}

func TestMarshalJUnit_NamesAndProperties(t *testing.T) {
	o := junitFixture(map[string][]junitReq{"cat-a": {{"CCC.C01", "CCC.C01.TR01", gemara.Passed, "ok"}}}, "cat-a")
	o.Evaluation_Suites[0].EvaluationLog.Evaluations = append(o.Evaluation_Suites[0].EvaluationLog.Evaluations,
		nil,
		&gemara.ControlEvaluation{Name: "Unnamed Control", AssessmentLogs: []*gemara.AssessmentLog{nil, {Requirement: gemara.EntryMapping{EntryId: "X.TR01"}, Result: gemara.Passed}}},
	)
	parsed, raw := parseJUnit(t, o)
	s := parsed.Suites[0]
	if s.Name != "cat-a" {
		t.Errorf("suite name = %q, want the catalog id", s.Name)
	}
	var got []string
	for _, c := range s.Cases {
		got = append(got, c.Classname+"/"+c.Name)
	}
	if strings.Join(got, " ") != "my-service.CCC.C01/CCC.C01.TR01 my-service.Unnamed Control/X.TR01" {
		t.Errorf("testcases = %v:\n%s", got, raw)
	}
	props := map[string]string{}
	for _, p := range s.Properties {
		props[p.Name] = p.Value
	}
	for k, v := range map[string]string{"catalog": "cat-a", "plugin": "my-plugin", "plugin-version": "1.2.3", "service": "my-service", "result": "Passed"} {
		if props[k] != v {
			t.Errorf("property %s = %q, want %q", k, props[k], v)
		}
	}
	if _, ok := props["corrupted-state"]; ok || s.SystemErr != "" {
		t.Errorf("a clean suite is marked corrupted:\n%s", raw)
	}
}

func TestMarshalJUnit_CorruptedSuite(t *testing.T) {
	o := junitFixture(map[string][]junitReq{"cat-a": {{"C01", "C01.TR01", gemara.Passed, ""}}}, "cat-a")
	o.Evaluation_Suites[0].CorruptedState = true
	parsed, raw := parseJUnit(t, o)
	s := parsed.Suites[0]
	var corrupted bool
	for _, p := range s.Properties {
		corrupted = corrupted || (p.Name == "corrupted-state" && p.Value == "true")
	}
	if !corrupted || !strings.Contains(s.SystemErr, "the target may be in a bad state") {
		t.Errorf("a corrupted suite is not marked:\n%s", raw)
	}
}

// A corrupted target turns the report red whatever its requirements found,
// with one error named after the catalog.
func TestMarshalJUnit_CorruptedSuiteIsRed(t *testing.T) {
	for _, tc := range []struct {
		result           gemara.Result
		reqs             []junitReq
		failures, errors int
	}{
		{result: gemara.Passed, reqs: []junitReq{{"C01", "C01.TR01", gemara.Passed, ""}}, errors: 1},
		{result: gemara.Failed, reqs: []junitReq{{"C01", "C01.TR01", gemara.Failed, ""}}, failures: 1, errors: 1},
		// Without a requirement result, the corrupted case is the only one: a
		// second one would have the same name and classname.
		{result: gemara.Unknown, errors: 1},
	} {
		t.Run(fmt.Sprintf("%v with %d cases", tc.result, len(tc.reqs)), func(t *testing.T) {
			o := junitFixture(map[string][]junitReq{"cat": tc.reqs}, "cat")
			o.Evaluation_Suites[0].Result = tc.result
			o.Evaluation_Suites[0].CorruptedState = true
			parsed, raw := parseJUnit(t, o)
			s := parsed.Suites[0]
			if s.Failures != tc.failures || s.Errors != tc.errors || parsed.Errors != tc.errors || s.Tests != len(tc.reqs)+1 || len(s.Cases) != s.Tests {
				t.Fatalf("failures, errors, tests = %d, %d, %d; want %d, %d, %d:\n%s",
					s.Failures, s.Errors, s.Tests, tc.failures, tc.errors, len(tc.reqs)+1, raw)
			}
			c := s.Cases[len(s.Cases)-1]
			if c.Name != "cat" || c.Classname != "my-service.cat" || c.Error == nil || c.Error.Type != "corrupted-state" ||
				!strings.Contains(c.Error.Message, "catalog cat left its target in a corrupted state") {
				t.Errorf("testcase = %+v:\n%s", c, raw)
			}
		})
	}
}

// A run whose change fails to revert exits with an internal error although
// every requirement passed, so its report must not be all green.
func TestMarshalJUnit_FailedRevertIsRed(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Invasive = true
	cfg.Policy.ControlCatalogs = []string{"cat"}
	cat := getTestCatalogWithID("cat")
	change := Change{Description: "a change that does not revert"}
	change.AddFunctions(
		func(any) (any, error) { return nil, nil },
		func(any) error { return errors.New("revert failed") })
	cm := &ChangeManager{}
	cm.AddChange("change", change)
	step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		cm.Apply("change", "target", nil)
		return gemara.Passed, "passed", gemara.High
	}
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat", catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step}}},
	}}
	o.AddChangeManager(cm)
	err := o.Mobilize()
	if code := ExitCodeFor(o, err); code != shared.InternalError {
		t.Fatalf("exit code = %d (%v), want InternalError", code, err)
	}
	if got := o.Evaluation_Suites[0].Result; got != gemara.Passed {
		t.Fatalf("suite result = %v, want Passed", got)
	}
	parsed, raw := parseJUnit(t, o)
	if parsed.Failures != 0 || parsed.Errors != 1 || parsed.Tests != 2 {
		t.Errorf("a run with a corrupted target is not red:\n%s", raw)
	}
}

func TestMarshalJUnit_Details(t *testing.T) {
	log := &gemara.AssessmentLog{
		Requirement:     gemara.EntryMapping{EntryId: "C01.TR01"},
		Description:     "All traffic MUST use TLS.",
		Result:          gemara.Failed,
		Message:         "port 80 is open",
		ConfidenceLevel: gemara.High,
		Applicability:   []string{"tlp-green", "tlp-amber"},
		Steps:           []gemara.AssessmentStep{gemara.NamedStep("checkPorts", step_Pass), gemara.NamedStep("checkTLS", step_Fail)},
		StepsExecuted:   2,
		Recommendation:  "Close port 80.",
		Evidence: []gemara.Evidence{
			{Id: "ev-1", Type: "ai-assessment", Description: "AI Assisted Review"},
			{Id: "ev-2"},
		},
	}
	c := junitContext{controlID: "C01", control: "Encrypt Data for Transmission", requirementText: "Traffic MUST include a TLS handshake."}
	got := junitDetails(c, log)
	want := "Requirement: C01.TR01\n" +
		"Requirement text: Traffic MUST include a TLS handshake.\n" +
		"Control: Encrypt Data for Transmission\n" +
		"Description: All traffic MUST use TLS.\n" +
		"Result: Failed\n" +
		"Message: port 80 is open\n" +
		"Confidence: High\n" +
		"Applicability: tlp-green, tlp-amber\n" +
		"Steps: checkPorts, checkTLS\n" +
		"Steps executed: 2\n" +
		"Recommendation: Close port 80.\n" +
		"Evidence: ev-1 (ai-assessment): AI Assisted Review\n" +
		"Evidence: ev-2\n"
	if got != want {
		t.Errorf("details:\n%s\nwant:\n%s", got, want)
	}

	t.Run("empty fields are left out", func(t *testing.T) {
		got := junitDetails(junitContext{controlID: "C01", control: "C01"}, &gemara.AssessmentLog{Requirement: gemara.EntryMapping{EntryId: "C01.TR01"}, Result: gemara.Unknown})
		if got != "Requirement: C01.TR01\nResult: Unknown\nConfidence: Undetermined\n" {
			t.Errorf("details:\n%s", got)
		}
	})

	t.Run("each outcome carries the details", func(t *testing.T) {
		for _, result := range []gemara.Result{gemara.Passed, gemara.Failed, gemara.NeedsReview, gemara.Unknown} {
			l := *log
			l.Result = result
			tc, _ := junitCase(c, &l)
			var text string
			switch {
			case tc.Failure != nil:
				text = tc.Failure.Text
			case tc.Error != nil:
				text = tc.Error.Text
			default:
				text = tc.SystemOut
			}
			if !strings.Contains(text, "Recommendation: Close port 80.") || !strings.Contains(text, "Result: "+result.String()) {
				t.Errorf("%v case is missing its details: %+v", result, tc)
			}
		}
	})

	t.Run("a skipped case without a message names its result", func(t *testing.T) {
		for _, result := range []gemara.Result{gemara.NotApplicable, gemara.NotRun} {
			tc, _ := junitCase(junitContext{controlID: "C01"}, &gemara.AssessmentLog{Result: result})
			if tc.Skipped == nil || tc.Skipped.Message != result.String() {
				t.Errorf("%v skipped = %+v", result, tc.Skipped)
			}
		}
	})
}

func TestMarshalJUnit_Escaping(t *testing.T) {
	message := `bucket "a<b>" & 'c'` + "\x00\x1b end"
	o := junitFixture(map[string][]junitReq{"cat <&>": {{"C<01>", "C01.TR&01", gemara.Failed, message}}}, "cat <&>")
	parsed, raw := parseJUnit(t, o)
	c := parsed.Suites[0].Cases[0]
	if parsed.Suites[0].Name != "cat <&>" || c.Classname != "my-service.C<01>" || c.Name != "C01.TR&01" {
		t.Errorf("names do not round trip: %q %q %q", parsed.Suites[0].Name, c.Classname, c.Name)
	}
	// Characters XML 1.0 cannot hold become U+FFFD; the rest round trips.
	if want := `bucket "a<b>" & 'c'` + "\uFFFD\uFFFD end"; c.Failure.Message != want {
		t.Errorf("message = %q, want %q", c.Failure.Message, want)
	}
	if strings.ContainsAny(raw, "\x00\x1b") {
		t.Errorf("output holds characters XML cannot:\n%q", raw)
	}
}

func TestMarshalJUnit_Times(t *testing.T) {
	timed := func(start, end string) *gemara.AssessmentLog {
		return &gemara.AssessmentLog{Requirement: gemara.EntryMapping{EntryId: "TR"}, Result: gemara.Passed, Start: gemara.Datetime(start), End: gemara.Datetime(end)}
	}
	for _, tc := range []struct {
		name, start, end, want string
	}{
		{"three seconds", "2026-01-02T03:04:05Z", "2026-01-02T03:04:08Z", "3.000"},
		{"across zones", "2026-01-02T03:04:05+01:00", "2026-01-02T02:04:07Z", "2.000"},
		{"same second", "2026-01-02T03:04:05Z", "2026-01-02T03:04:05Z", "0.000"},
		{"no end", "2026-01-02T03:04:05Z", "", "0.000"},
		{"no start", "", "2026-01-02T03:04:05Z", "0.000"},
		{"end before start", "2026-01-02T03:04:05Z", "2026-01-02T03:04:01Z", "0.000"},
		{"unreadable", "yesterday", "today", "0.000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := junitCase(junitContext{controlID: "C"}, timed(tc.start, tc.end)); got.Time != tc.want {
				t.Errorf("time = %s, want %s", got.Time, tc.want)
			}
		})
	}

	t.Run("suites and the root sum their cases", func(t *testing.T) {
		o := junitFixture(map[string][]junitReq{
			"a": {{"C", "TR01", gemara.Passed, ""}, {"C", "TR02", gemara.Failed, ""}},
			"b": {{"C", "TR01", gemara.Passed, ""}},
		}, "a", "b")
		logs := []*gemara.AssessmentLog{
			o.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[0],
			o.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[1],
			o.Evaluation_Suites[1].EvaluationLog.Evaluations[0].AssessmentLogs[0],
		}
		for i, secs := range []int{2, 3, 4} {
			start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			logs[i].Start = gemara.Datetime(start.Format(time.RFC3339))
			logs[i].End = gemara.Datetime(start.Add(time.Duration(secs) * time.Second).Format(time.RFC3339))
		}
		parsed, raw := parseJUnit(t, o)
		if parsed.Suites[0].Time != "5.000" || parsed.Suites[1].Time != "4.000" || parsed.Time != "9.000" {
			t.Errorf("times = %s, %s, root %s:\n%s", parsed.Suites[0].Time, parsed.Suites[1].Time, parsed.Time, raw)
		}
	})
}

func TestMarshalJUnit_Timestamp(t *testing.T) {
	for date, want := range map[string]string{
		"2026-01-02T03:04:05Z":      "2026-01-02T03:04:05",
		"2026-01-02T03:04:05+05:30": "2026-01-01T21:34:05",
		"":                          "",
		"not a date":                "",
	} {
		o := junitFixture(map[string][]junitReq{"cat": nil}, "cat")
		o.Evaluation_Suites[0].EvaluationLog.Metadata.Date = gemara.Datetime(date)
		parsed, raw := parseJUnit(t, o)
		if got := parsed.Suites[0].Timestamp; got != want {
			t.Errorf("date %q: timestamp = %q, want %q", date, got, want)
		}
		if want == "" && strings.Contains(raw, "timestamp=") {
			t.Errorf("date %q: an empty timestamp attribute is written:\n%s", date, raw)
		}
	}
}

func TestMarshalJUnit_NoSuites(t *testing.T) {
	parsed, raw := parseJUnit(t, &EvaluationOrchestrator{ServiceName: "svc"})
	if parsed.Tests != 0 || len(parsed.Suites) != 0 || parsed.Time != "0.000" {
		t.Errorf("empty run:\n%s", raw)
	}
	if !strings.HasPrefix(raw, xml.Header) || !strings.HasSuffix(raw, "</testsuites>\n") {
		t.Errorf("want an XML declaration and a closed root:\n%s", raw)
	}
}

// TestMarshalJUnit_Document pins the whole document for a small run, so a
// change to the layout shows up in review.
func TestMarshalJUnit_Document(t *testing.T) {
	o := junitFixture(map[string][]junitReq{"cat": {
		{"C01", "C01.TR01", gemara.Passed, "ok"},
		{"C01", "C01.TR02", gemara.Failed, "bad"},
		{"C02", "C02.TR01", gemara.NotApplicable, ""},
	}}, "cat")
	o.Evaluation_Suites[0].EvaluationLog.Metadata.Date = "2026-01-02T03:04:05Z"
	_, raw := parseJUnit(t, o)
	want := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites name="my-service" tests="3" failures="1" errors="0" time="0.000">
  <testsuite name="cat" tests="3" failures="1" errors="0" skipped="1" time="0.000" timestamp="2026-01-02T03:04:05">
    <properties>
      <property name="catalog" value="cat"></property>
      <property name="plugin" value="my-plugin"></property>
      <property name="plugin-version" value="1.2.3"></property>
      <property name="service" value="my-service"></property>
      <property name="result" value="Failed"></property>
    </properties>
    <testcase name="C01.TR01" classname="my-service.C01" time="0.000">
      <system-out>Requirement: C01.TR01&#xA;Control: C01 name&#xA;Result: Passed&#xA;Message: ok&#xA;Confidence: Undetermined&#xA;</system-out>
    </testcase>
    <testcase name="C01.TR02" classname="my-service.C01" time="0.000">
      <failure message="bad" type="Failed">Requirement: C01.TR02&#xA;Control: C01 name&#xA;Result: Failed&#xA;Message: bad&#xA;Confidence: Undetermined&#xA;</failure>
    </testcase>
    <testcase name="C02.TR01" classname="my-service.C02" time="0.000">
      <skipped message="Not Applicable"></skipped>
    </testcase>
  </testsuite>
</testsuites>
`
	if raw != want {
		t.Errorf("document:\n%s\nwant:\n%s", raw, want)
	}
}

// A CI system can read the reports of several targets in one job. GitLab
// keeps one case per suite name, classname and name, so two targets that fail
// the same requirement, or cannot run the same catalog, need distinct keys.
func TestMarshalJUnit_TargetsStayDistinct(t *testing.T) {
	for _, tc := range []struct {
		name string
		reqs []junitReq
	}{
		{"same requirement fails", []junitReq{
			{"C01", "C01.TR01", gemara.Passed, "ok"},
			{"C01", "C01.TR02", gemara.Failed, "bad"},
			{"C02", "C02.TR01", gemara.NotApplicable, ""},
		}},
		{"same catalog cannot run", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type key struct{ suite, classname, name string }
			seen := map[key]string{}
			for _, target := range []string{"api", "worker"} {
				o := junitFixture(map[string][]junitReq{"cat": tc.reqs}, "cat")
				o.ServiceName = target
				o.Evaluation_Suites[0].Result = gemara.Failed
				for _, eval := range o.Evaluation_Suites[0].EvaluationLog.Evaluations {
					for _, log := range eval.AssessmentLogs {
						log.Message = target + ": " + log.Message
					}
				}
				parsed, raw := parseJUnit(t, o)
				failures := 0
				for _, s := range parsed.Suites {
					for _, c := range s.Cases {
						k := key{s.Name, c.Classname, c.Name}
						if other, ok := seen[k]; ok {
							t.Errorf("targets %s and %s share the key %+v", other, target, k)
						}
						seen[k] = target
						if c.Failure != nil {
							failures++
						}
					}
				}
				if failures != 1 {
					t.Errorf("target %s has %d failures, want 1:\n%s", target, failures, raw)
				}
			}
		})
	}
}

func TestWriteResults_JUnit(t *testing.T) {
	path := writeResultsFixture(t, "junit", false, nil)
	if filepath.Ext(path) != ".xml" {
		t.Fatalf("results path = %s, want a .xml file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("expected junit output at %s: %v", path, err)
	}
	var parsed junitTestSuites
	if err := xml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("junit output does not parse: %v\n%s", err, data)
	}
	if parsed.Name != "test-service" || len(parsed.Suites) != 1 || parsed.Suites[0].Name != "test-catalog" || parsed.Tests != 1 {
		t.Errorf("unexpected report:\n%s", data)
	}
	if bytes.Contains(data, []byte("Payload")) {
		t.Errorf("junit output mentions the payload:\n%s", data)
	}
}

func TestWriteResults_UnsupportedOutputNamesJUnit(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Output = "csv"
	cfg.Write = true
	cfg.WriteDirectory = t.TempDir()
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg}
	err := o.WriteResults()
	if err == nil || !strings.Contains(err.Error(), "'gemara', 'junit', and 'markdown'") {
		t.Errorf("err = %v, want it to list junit", err)
	}
}

// A run through Mobilize records each assessment's start and end and its
// named steps; the JUnit report carries both.
func TestMarshalJUnit_AfterMobilize(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Policy.ControlCatalogs = []string{"cat"}
	cat := getTestCatalogWithID("cat")
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat", catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{
			"CCC.Core.C01.TR01": {gemara.NamedStep("checkTLS", step_Fail)},
		}},
	}}
	if err := o.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}
	parsed, raw := parseJUnit(t, o)
	c := parsed.Suites[0].Cases[0]
	if c.Name != "CCC.Core.C01.TR01" || c.Classname != "test-service.CCC.Core.C01" || c.Failure == nil {
		t.Fatalf("testcase = %+v:\n%s", c, raw)
	}
	for _, want := range []string{
		"Requirement text: When a port is exposed for non-SSH network traffic, all traffic MUST include a TLS handshake.",
		"Control: Encrypt Data for Transmission",
		"Steps: checkTLS",
		"Message: This step always fails",
		"Description: Ensure that all communications are encrypted in transit.",
	} {
		if !strings.Contains(c.Failure.Text, want) {
			t.Errorf("failure text is missing %q:\n%s", want, c.Failure.Text)
		}
	}
	if parsed.Suites[0].Timestamp == "" {
		t.Errorf("no timestamp from the evaluation log's date:\n%s", raw)
	}
}

// junitSchema is what the common JUnit schema, Jenkins' junit-10.xsd, allows:
// each element's attributes. Readers that validate reject anything else, so
// a report uses only these.
var junitSchema = map[string][]string{
	"testsuites": {"name", "time", "tests", "failures", "errors"},
	"testsuite":  {"name", "tests", "failures", "errors", "group", "time", "skipped", "timestamp", "hostname", "id", "package", "file", "log", "url", "version"},
	"properties": {},
	"property":   {"name", "value"},
	"testcase":   {"name", "time", "classname", "group"},
	"failure":    {"type", "message"},
	"error":      {"type", "message"},
	"skipped":    {"type", "message"},
	"system-out": {},
	"system-err": {},
}

func TestMarshalJUnit_OnlySchemaElementsAndAttributes(t *testing.T) {
	var reqs []junitReq
	for _, r := range allResults {
		reqs = append(reqs, junitReq{"C01", "TR-" + r.String(), r, "message"})
	}
	o := junitFixture(map[string][]junitReq{"cat-a": reqs, "cat-b": nil}, "cat-a", "cat-b")
	o.Evaluation_Suites[0].CorruptedState = true
	o.Evaluation_Suites[0].EvaluationLog.Metadata.Date = "2026-01-02T03:04:05Z"
	data, err := o.marshalJUnit()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		allowed, ok := junitSchema[start.Name.Local]
		if !ok {
			t.Errorf("element <%s> is not in the JUnit schema", start.Name.Local)
			continue
		}
		seen[start.Name.Local] = true
		for _, attr := range start.Attr {
			if !slices.Contains(allowed, attr.Name.Local) {
				t.Errorf("<%s %s=...> is not allowed by the JUnit schema", start.Name.Local, attr.Name.Local)
			}
		}
	}
	// The fixture must reach every element, or the check proves little.
	for name := range junitSchema {
		if !seen[name] {
			t.Errorf("the fixture never writes <%s>", name)
		}
	}
}

func TestJUnitEvidence(t *testing.T) {
	for _, tc := range []struct {
		evidence gemara.Evidence
		want     string
	}{
		{gemara.Evidence{Id: "ev", Type: "ai-assessment", Description: "review"}, "ev (ai-assessment): review"},
		{gemara.Evidence{Id: "ev", Type: "ai-assessment"}, "ev (ai-assessment)"},
		{gemara.Evidence{Type: "ai-assessment", Description: "review"}, "(ai-assessment): review"},
		{gemara.Evidence{Id: "ev", Description: "review"}, "ev: review"},
		{gemara.Evidence{Description: "review"}, "review"},
		{gemara.Evidence{}, ""},
	} {
		if got := junitEvidence(tc.evidence); got != tc.want {
			t.Errorf("junitEvidence(%+v) = %q, want %q", tc.evidence, got, tc.want)
		}
	}
	// Evidence with nothing to show adds no line.
	got := junitDetails(junitContext{}, &gemara.AssessmentLog{Evidence: []gemara.Evidence{{}}})
	if strings.Contains(got, "Evidence") {
		t.Errorf("empty evidence printed a line:\n%s", got)
	}
}

func TestRequirementTexts(t *testing.T) {
	if got := requirementTexts(nil); len(got) != 0 {
		t.Errorf("a nil catalog gave %v", got)
	}
	cat := &gemara.ControlCatalog{Controls: []gemara.Control{
		{Id: "C01", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "C01.TR01", Text: "one"}, {Id: "C01.TR02", Text: "two"}}},
		{Id: "C02"},
		{Id: "C03", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "C03.TR01", Text: "three"}}},
	}}
	got := requirementTexts(cat)
	if len(got) != 3 || got[requirementKey{"C01", "C01.TR02"}] != "two" || got[requirementKey{"C03", "C03.TR01"}] != "three" {
		t.Errorf("texts = %v", got)
	}

	t.Run("a suite quotes its catalog", func(t *testing.T) {
		o := junitFixture(map[string][]junitReq{"cat": {{"C01", "C01.TR02", gemara.Failed, ""}, {"C09", "C09.TR01", gemara.Failed, ""}}}, "cat")
		o.Evaluation_Suites[0].catalog = cat
		parsed, raw := parseJUnit(t, o)
		cases := parsed.Suites[0].Cases
		if !strings.Contains(cases[0].Failure.Text, "Requirement text: two\n") {
			t.Errorf("C01.TR02 does not quote its text:\n%s", raw)
		}
		if strings.Contains(cases[1].Failure.Text, "Requirement text") {
			t.Errorf("a requirement missing from the catalog got a text:\n%s", raw)
		}
	})

	t.Run("controls that share a requirement id keep their own text", func(t *testing.T) {
		o := junitFixture(map[string][]junitReq{"cat": {{"C01", "TR01", gemara.Failed, ""}, {"C02", "TR01", gemara.Failed, ""}}}, "cat")
		o.Evaluation_Suites[0].catalog = &gemara.ControlCatalog{Controls: []gemara.Control{
			{Id: "C01", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "TR01", Text: "first"}}},
			{Id: "C02", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "TR01", Text: "second"}}},
		}}
		parsed, raw := parseJUnit(t, o)
		for i, want := range []string{"first", "second"} {
			if c := parsed.Suites[0].Cases[i]; !strings.Contains(c.Failure.Text, "Requirement text: "+want+"\n") {
				t.Errorf("%s/%s does not quote %q:\n%s", c.Classname, c.Name, want, raw)
			}
		}
	})
}

// JUnit and SARIF output must agree on what each result means. SARIF comes
// from gemara's converter: Failed is kind "fail", Needs Review "review",
// Unknown "open", Passed "pass", and Not Applicable and Not Run are left out.
// Both are written through WriteResults from the same run.
func TestWriteResults_JUnitAgreesWithSARIF(t *testing.T) {
	junitFor := map[string]string{"fail": "failure", "review": "failure", "open": "error", "pass": ""}
	for _, result := range allResults {
		t.Run(result.String(), func(t *testing.T) {
			write := func(output string) []byte {
				cfg := setBasicConfig()
				cfg.Output = output
				cfg.Write = true
				cfg.WriteDirectory = t.TempDir()
				o := junitFixture(map[string][]junitReq{"cat": {{"C01", "C01.TR01", result, "message"}}}, "cat")
				o.ServiceName = "svc"
				o.config = cfg
				for _, suite := range o.Evaluation_Suites {
					suite.config = cfg
				}
				if err := o.WriteResults(); err != nil {
					t.Fatalf("WriteResults(%s): %v", output, err)
				}
				ext := map[string]string{"junit": "xml", "sarif": "sarif"}[output]
				data, err := os.ReadFile(filepath.Join(cfg.WriteDirectory, "svc", "svc."+ext))
				if err != nil {
					t.Fatal(err)
				}
				return data
			}

			var sarif struct {
				Runs []struct {
					Results []struct {
						RuleID string `json:"ruleId"`
						Kind   string `json:"kind"`
					} `json:"results"`
				} `json:"runs"`
			}
			if err := json.Unmarshal(write("sarif"), &sarif); err != nil {
				t.Fatal(err)
			}
			var junit junitTestSuites
			if err := xml.Unmarshal(write("junit"), &junit); err != nil {
				t.Fatal(err)
			}
			c := junit.Suites[0].Cases[0]
			got := ""
			switch {
			case c.Failure != nil:
				got = "failure"
			case c.Error != nil:
				got = "error"
			case c.Skipped != nil:
				got = "skipped"
			}

			results := sarif.Runs[0].Results
			if len(results) == 0 {
				if got != "skipped" {
					t.Errorf("SARIF leaves %v out, but JUnit renders it as %q, not skipped", result, got)
				}
				return
			}
			want, ok := junitFor[results[0].Kind]
			if !ok {
				t.Fatalf("SARIF kind %q for %v has no JUnit counterpart", results[0].Kind, result)
			}
			if got != want {
				t.Errorf("SARIF kind %q for %v, but JUnit renders %q, want %q", results[0].Kind, result, got, want)
			}
		})
	}
}

// FuzzMarshalJUnit checks that any ids and message make well formed XML that
// reads back as written, except for characters XML cannot hold.
func FuzzMarshalJUnit(f *testing.F) {
	for _, seed := range []string{"", "plain", `<&>"'`, "\x00\x1b\uFFFE", "]]>", "line\nbreak\ttab\r", "\xff\xfe bad utf-8"} {
		f.Add(seed, seed)
	}
	f.Fuzz(func(t *testing.T, id, message string) {
		o := junitFixture(map[string][]junitReq{id: {{id, id, gemara.Failed, message}}}, id)
		data, err := o.marshalJUnit()
		if err != nil {
			t.Fatal(err)
		}
		var parsed junitTestSuites
		if err := xml.Unmarshal(data, &parsed); err != nil {
			t.Fatalf("not well formed for id %q, message %q: %v\n%s", id, message, err, data)
		}
		c := parsed.Suites[0].Cases[0]
		if want := xmlSafe(message); c.Failure.Message != want {
			t.Errorf("message %q read back as %q, want %q", message, c.Failure.Message, want)
		}
		if want := xmlSafe(id); c.Name != want || parsed.Suites[0].Name != want {
			t.Errorf("id %q read back as %q and %q, want %q", id, c.Name, parsed.Suites[0].Name, want)
		}
	})
}

// xmlSafe is s as it reads back from XML: encoding/xml writes each rune XML
// 1.0 cannot hold, and each byte that is not UTF-8, as U+FFFD. It escapes
// tabs and line breaks, so they read back as they were.
func xmlSafe(s string) string {
	var b strings.Builder
	// Ranging over a string yields U+FFFD for each byte that is not UTF-8.
	for _, r := range s {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			b.WriteRune(r)
		} else {
			b.WriteRune('\uFFFD')
		}
	}
	return b.String()
}
