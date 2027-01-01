package pluginkit

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gemaraproj/go-gemara"
)

// JUnit XML has no published standard. These types follow the shape that
// Jenkins, GitLab, Azure Pipelines and most JUnit report actions read: a
// <testsuites> root with one <testsuite> per catalog and one <testcase> per
// requirement. Only attributes the common JUnit schema (Jenkins junit-10.xsd)
// allows are written, so <testsuites> has no skipped count; each
// <testsuite> has one.

type junitTestSuites struct {
	XMLName  xml.Name         `xml:"testsuites"`
	Name     string           `xml:"name,attr"`
	Tests    int              `xml:"tests,attr"`
	Failures int              `xml:"failures,attr"`
	Errors   int              `xml:"errors,attr"`
	Time     string           `xml:"time,attr"`
	Suites   []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name       string          `xml:"name,attr"`
	Tests      int             `xml:"tests,attr"`
	Failures   int             `xml:"failures,attr"`
	Errors     int             `xml:"errors,attr"`
	Skipped    int             `xml:"skipped,attr"`
	Time       string          `xml:"time,attr"`
	Timestamp  string          `xml:"timestamp,attr,omitempty"`
	Properties []junitProperty `xml:"properties>property,omitempty"`
	Cases      []junitTestCase `xml:"testcase"`
	SystemErr  string          `xml:"system-err,omitempty"`
}

type junitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type junitTestCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitProblem `xml:"failure,omitempty"`
	Error     *junitProblem `xml:"error,omitempty"`
	Skipped   *junitSkipped `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

// junitProblem is a <failure> or an <error>.
type junitProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

type junitSkipped struct {
	Message string `xml:"message,attr,omitempty"`
}

// junitTimestampLayout is the timestamp layout JUnit readers expect: ISO 8601
// with no time zone. The SDK's dates are converted to UTC first.
const junitTimestampLayout = "2006-01-02T15:04:05"

// junitCorrupted is the <system-err> of a suite that may have left its target
// in a bad state.
const junitCorrupted = "corrupted-state: " + corruptedExplanation

// corruptedExplanation is what a corrupted state means.
const corruptedExplanation = "an invasive change failed to apply or revert, and the target may be in a bad state"

// marshalJUnit renders every suite as JUnit XML, one <testsuite> per catalog
// and one <testcase> per requirement:
//
//   - Failed and Needs Review are a <failure>, of type "Failed" or
//     "Needs Review", since both fail the run;
//   - Unknown is an <error>: the step could not tell;
//   - Not Applicable and Not Run are <skipped>;
//   - Passed is a plain testcase.
//
// A suite whose result fails the run but that has no failure or error of its
// own, such as one that could not run, gets one more case, named after the
// catalog. So does a suite that left its target in a corrupted state, whatever
// its requirements found: report viewers ignore the property and the
// <system-err> that also say so. The report is then red exactly when a suite's
// result fails the run or a target was left corrupted.
//
// The case is named after the requirement and its classname is the target and
// the control, as "target.control", so report viewers group requirements under
// their control and a CI job that reads several targets' reports keeps their
// cases apart. Its details quote the requirement's text from the catalog, as
// SARIF output does.
func (v *EvaluationOrchestrator) marshalJUnit() ([]byte, error) {
	root := junitTestSuites{Name: v.ServiceName, Suites: []junitTestSuite{}}
	var total time.Duration
	for _, suite := range v.Evaluation_Suites {
		js, elapsed := v.junitSuite(suite)
		root.Tests += js.Tests
		root.Failures += js.Failures
		root.Errors += js.Errors
		total += elapsed
		root.Suites = append(root.Suites, js)
	}
	root.Time = junitSeconds(total)

	out, err := xml.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(out, '\n')...), nil
}

// junitSuite renders one catalog's evaluation and returns the time its
// assessments took.
func (v *EvaluationOrchestrator) junitSuite(suite *EvaluationSuite) (junitTestSuite, time.Duration) {
	js := junitTestSuite{
		Name:      suite.CatalogId,
		Timestamp: junitTimestamp(suite.EvaluationLog.Metadata.Date),
		Properties: []junitProperty{
			{Name: "catalog", Value: suite.CatalogId},
			{Name: "plugin", Value: v.PluginName},
			{Name: "plugin-version", Value: v.PluginVersion},
			{Name: "service", Value: v.ServiceName},
			{Name: "result", Value: suite.Result.String()},
		},
		Cases: []junitTestCase{},
	}
	if suite.CorruptedState {
		js.Properties = append(js.Properties, junitProperty{Name: "corrupted-state", Value: "true"})
		js.SystemErr = junitCorrupted
	}
	texts := requirementTexts(suite.catalog)
	var total time.Duration
	for _, eval := range suite.EvaluationLog.Evaluations {
		if eval == nil {
			continue
		}
		controlID := eval.Control.EntryId
		if controlID == "" {
			controlID = eval.Name
		}
		for _, log := range eval.AssessmentLogs {
			if log == nil {
				continue
			}
			c := junitContext{target: v.ServiceName, controlID: controlID, control: eval.Name, requirementText: texts[requirementKey{eval.Control.EntryId, log.Requirement.EntryId}]}
			tc, elapsed := junitCase(c, log)
			switch {
			case tc.Failure != nil:
				js.Failures++
			case tc.Error != nil:
				js.Errors++
			case tc.Skipped != nil:
				js.Skipped++
			}
			total += elapsed
			js.Cases = append(js.Cases, tc)
		}
	}
	if tc, ok := junitSuiteCase(v.ServiceName, suite, js.Failures+js.Errors > 0); ok {
		if tc.Failure != nil {
			js.Failures++
		} else {
			js.Errors++
		}
		js.Cases = append(js.Cases, tc)
	}
	js.Tests = len(js.Cases)
	js.Time = junitSeconds(total)
	return js, total
}

// junitSuiteCase returns a testcase named after the catalog for a problem that
// no requirement's case shows, and reports false when there is none:
//
//   - an <error> for a suite that left its target in a corrupted state. The
//     run then exits with an internal error even if every requirement passed;
//   - otherwise, when red is false, a <failure> for a suite that ended Failed
//     or Needs Review and an <error> for one that ended Unknown, such as one
//     that could not run.
//
// red is whether the suite already has a failure or an error. A suite gets at
// most one such case, since two would share their name and classname.
func junitSuiteCase(target string, suite *EvaluationSuite, red bool) (junitTestCase, bool) {
	tc := junitTestCase{Name: suite.CatalogId, Classname: junitClassname(target, suite.CatalogId), Time: junitSeconds(0)}
	if suite.CorruptedState {
		tc.Error = &junitProblem{
			Message: fmt.Sprintf("catalog %s left its target in a corrupted state: %s; the plugin's log has the cause", suite.CatalogId, corruptedExplanation),
			Type:    "corrupted-state",
		}
		return tc, true
	}
	if red {
		return tc, false
	}
	problem := &junitProblem{
		Message: fmt.Sprintf("catalog %s ended %s with no requirement result that shows it; the plugin's log has the cause", suite.CatalogId, suite.Result),
		Type:    suite.Result.String(),
	}
	switch suite.Result {
	case gemara.Failed, gemara.NeedsReview:
		tc.Failure = problem
	case gemara.Unknown:
		tc.Error = problem
	default:
		return tc, false
	}
	return tc, true
}

// junitClassname is a testcase's classname: the target, then the control or
// catalog the case belongs to. The suite and case names are the same for every
// target, and GitLab keeps one case per suite name, classname and case name
// across all the reports of a job.
func junitClassname(target, id string) string {
	return target + "." + id
}

// junitContext is what a testcase takes from outside its assessment log.
type junitContext struct {
	target          string // the target the run evaluated
	controlID       string // the control id, or its name when it has none
	control         string // the control's title, as the SDK names the evaluation
	requirementText string // the requirement's text in the catalog
}

// requirementKey names a requirement within a catalog. Two controls can use
// the same requirement id, so the id alone is not enough.
type requirementKey struct {
	control, requirement string
}

// requirementTexts maps each requirement in catalog to its text. The catalog
// is the suite's, with imports resolved; it is nil for a suite that never ran.
func requirementTexts(catalog *gemara.ControlCatalog) map[requirementKey]string {
	texts := map[requirementKey]string{}
	if catalog == nil {
		return texts
	}
	for _, control := range catalog.Controls {
		for _, req := range control.AssessmentRequirements {
			texts[requirementKey{control.Id, req.Id}] = req.Text
		}
	}
	return texts
}

// junitCase renders one requirement's assessment.
func junitCase(c junitContext, log *gemara.AssessmentLog) (junitTestCase, time.Duration) {
	elapsed := junitElapsed(log.Start, log.End)
	tc := junitTestCase{
		Name:      log.Requirement.EntryId,
		Classname: junitClassname(c.target, c.controlID),
		Time:      junitSeconds(elapsed),
	}
	switch log.Result {
	case gemara.Failed, gemara.NeedsReview:
		tc.Failure = &junitProblem{Message: log.Message, Type: log.Result.String(), Text: junitDetails(c, log)}
	case gemara.Unknown:
		tc.Error = &junitProblem{Message: log.Message, Type: log.Result.String(), Text: junitDetails(c, log)}
	case gemara.NotApplicable, gemara.NotRun:
		message := log.Message
		if message == "" {
			message = log.Result.String()
		}
		tc.Skipped = &junitSkipped{Message: message}
	default:
		tc.SystemOut = junitDetails(c, log)
	}
	return tc, elapsed
}

// junitDetails is the body of a <failure> or <error>, or the <system-out> of
// a passing case: what the requirement asks, what the steps found, and what
// to do about it.
func junitDetails(c junitContext, log *gemara.AssessmentLog) string {
	var b strings.Builder
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, value)
		}
	}
	line("Requirement", log.Requirement.EntryId)
	line("Requirement text", c.requirementText)
	if c.control != c.controlID {
		line("Control", c.control)
	}
	line("Description", log.Description)
	line("Result", log.Result.String())
	line("Message", log.Message)
	line("Confidence", log.ConfidenceLevel.String())
	line("Applicability", strings.Join(log.Applicability, ", "))
	steps := make([]string, 0, len(log.Steps))
	for _, step := range log.Steps {
		steps = append(steps, step.String())
	}
	line("Steps", strings.Join(steps, ", "))
	if log.StepsExecuted > 0 {
		line("Steps executed", strconv.FormatInt(log.StepsExecuted, 10))
	}
	line("Recommendation", log.Recommendation)
	for _, e := range log.Evidence {
		line("Evidence", junitEvidence(e))
	}
	return b.String()
}

// junitEvidence describes one piece of evidence on a line, as
// "id (type): description" with any empty part left out. The payload is left
// to the yaml and json outputs.
func junitEvidence(e gemara.Evidence) string {
	text := e.Id
	if e.Type != "" {
		text = strings.TrimSpace(text + " (" + string(e.Type) + ")")
	}
	if e.Description != "" {
		if text != "" {
			text += ": "
		}
		text += e.Description
	}
	return text
}

// junitElapsed is the time between an assessment's start and end, or zero
// when either is missing or unreadable. gemara records both to the second.
func junitElapsed(start, end gemara.Datetime) time.Duration {
	s, err := time.Parse(time.RFC3339, string(start))
	if err != nil {
		return 0
	}
	e, err := time.Parse(time.RFC3339, string(end))
	if err != nil || e.Before(s) {
		return 0
	}
	return e.Sub(s)
}

// junitSeconds formats a duration the way JUnit's time attributes expect:
// seconds, with milliseconds.
func junitSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

// junitTimestamp converts an RFC 3339 date to JUnit's layout, or returns ""
// so the attribute is left out.
func junitTimestamp(date gemara.Datetime) string {
	t, err := time.Parse(time.RFC3339, string(date))
	if err != nil {
		return ""
	}
	return t.UTC().Format(junitTimestampLayout)
}
