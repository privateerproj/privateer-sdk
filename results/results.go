// Package results reads the result files a run writes and summarizes them.
//
// It lives beside the code that writes those files, so that a change to the
// format and to its reader land together. pluginkit writes each target's
// results to <write-directory>/<target>/<target>.<ext>.
package results

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/goccy/go-yaml"

	"github.com/privateerproj/privateer-sdk/utils"
)

// order lists results from worst to best, with the precedence
// gemara.UpdateAggregateResult gives them: Not Run overrides nothing.
var order = []string{
	gemara.Failed.String(),
	gemara.Unknown.String(),
	gemara.NeedsReview.String(),
	gemara.Passed.String(),
	gemara.NotApplicable.String(),
	gemara.NotRun.String(),
}

// Order returns every result value, worst first: the strings used in Report,
// as a run writes them.
func Order() []string {
	return slices.Clone(order)
}

// Report summarizes the results under one directory. Its JSON field names are
// a stable output contract.
//
// Counts, here and on Target and Suite, counts findings by result. That is one
// for each control, plus one for each suite or target whose own result no
// control shows: a suite that failed before evaluating or was left corrupted,
// and a target whose results could not be read. So the total can exceed the
// number of controls.
type Report struct {
	Directory string         `json:"directory"`
	Targets   []Target       `json:"targets"`
	Counts    map[string]int `json:"counts"`
}

// Count is the number of findings with any of the given results.
func (r Report) Count(results ...string) int {
	n := 0
	for _, result := range results {
		n += r.Counts[result]
	}
	return n
}

// Target summarizes one target's result file.
type Target struct {
	Target        string `json:"target"`
	File          string `json:"file"`
	Plugin        string `json:"plugin,omitempty"`
	PluginVersion string `json:"pluginVersion,omitempty"`
	// Result is the worst result of any suite or control, Failed when a suite
	// was left corrupted, and Unknown when there was no result file to read.
	Result string         `json:"result"`
	Counts map[string]int `json:"counts"`
	Suites []Suite        `json:"suites"`
	// Note explains a result file that could not be summarized.
	Note string `json:"note,omitempty"`
}

// Suite summarizes the evaluation of one catalog.
type Suite struct {
	Name    string `json:"name"`
	Catalog string `json:"catalog,omitempty"`
	Result  string `json:"result"`
	// Corrupted reports that a change could not be undone, so the target may
	// be left modified.
	Corrupted bool           `json:"corrupted,omitempty"`
	Counts    map[string]int `json:"counts"`
	Controls  []Control      `json:"controls"`
}

// Control is one control's result.
type Control struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Result  string `json:"result"`
	Message string `json:"message,omitempty"`
	// Assessments holds only those that did not pass and were applicable.
	Assessments []Assessment `json:"assessments,omitempty"`
}

// Assessment is the result of one assessment requirement.
type Assessment struct {
	Requirement    string `json:"requirement"`
	Result         string `json:"result"`
	Message        string `json:"message,omitempty"`
	Recommendation string `json:"recommendation,omitempty"`
}

// Summarize reads every target's result file under dir, or only target's when
// it is not empty. Target names match case-insensitively. Finding nothing is
// an error, so that a caller gating on the report cannot pass without having
// read anything.
//
// A target whose results cannot be summarized is listed with a Note and counted
// once as Unknown: one with a log but no result file, because the plugin failed
// before writing, or one with a SARIF, JUnit or Markdown file, which are not
// read. One whose files cannot be accessed or parsed is listed the same way and
// also returned as an error, alongside a report of every other target.
// A valid result file with no suites reports Not Run with no findings.
//
// dir is expected to hold the results of a single run. A directory reused
// between runs can still hold an earlier run's file for a target that wrote
// none this time.
func Summarize(dir, target string) (Report, error) {
	report := Report{Directory: dir, Targets: []Target{}, Counts: map[string]int{}}

	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return report, fmt.Errorf("no results directory %s: %w", dir, err)
	}
	if err != nil {
		return report, fmt.Errorf("reading results directory: %w", err)
	}

	var broken []error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || (target != "" && !strings.EqualFold(name, utils.SafeFileName(target))) {
			continue
		}
		summary, found, err := summarizeTarget(filepath.Join(dir, name), name)
		if err != nil {
			broken = append(broken, err)
		}
		if !found {
			continue
		}
		report.Targets = append(report.Targets, summary)
		for result, n := range summary.Counts {
			report.Counts[result] += n
		}
	}

	if len(report.Targets) == 0 {
		if target != "" {
			return report, fmt.Errorf("no results for target %q in %s", target, dir)
		}
		return report, fmt.Errorf("no result files in %s", dir)
	}
	return report, errors.Join(broken...)
}

// summarizeTarget summarizes the target whose directory is dir. found is false
// when the run left nothing for it. A target that cannot be read is found, as
// Unknown, and its error returned, so that the other targets are still read.
func summarizeTarget(dir, name string) (summary Target, found bool, err error) {
	file, err := newestFile(dir, name)
	if err != nil {
		return unread(name, "", err.Error()), true, err
	}
	if file != "" {
		summary, err = summarizeFile(name, file)
		if err != nil {
			return unread(name, file, err.Error()), true, err
		}
		return summary, true, nil
	}
	logged, err := hasLog(dir, name)
	if err != nil {
		return unread(name, "", err.Error()), true, err
	}
	if logged {
		return unread(name, "", "the run logged this target but wrote no results; see its log"), true, nil
	}
	return Target{}, false, nil
}

// unread is a target whose results are not known. It is counted, so that a
// caller gating on the counts does not pass it.
func unread(target, file, note string) Target {
	unknown := gemara.Unknown.String()
	return Target{
		Target: target, File: file, Result: unknown, Note: note,
		Counts: map[string]int{unknown: 1}, Suites: []Suite{},
	}
}

// hasLog reports whether a run started the target: a plugin opens
// <target>.log before it evaluates.
func hasLog(dir, target string) (bool, error) {
	info, err := os.Stat(filepath.Join(dir, target+".log"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading results: %w", err)
	}
	return !info.IsDir(), nil
}

// newestFile returns the most recently written result file for target, since
// the output format can change between runs, or "" when there is none.
func newestFile(dir, target string) (string, error) {
	var path string
	var newest time.Time
	for _, ext := range []string{".yaml", ".yml", ".json", ".sarif", ".xml", ".md"} {
		candidate := filepath.Join(dir, target+ext)
		info, err := os.Stat(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("reading results: %w", err)
		}
		if !info.IsDir() && (path == "" || info.ModTime().After(newest)) {
			path, newest = candidate, info.ModTime()
		}
	}
	return path, nil
}

// The raw types are the parts of a result file that are summarized. Results
// are read as strings, so that a value this version does not know becomes
// Unknown instead of failing the whole file.
type rawFile struct {
	PluginName    string     `json:"plugin-name" yaml:"plugin-name"`
	PluginVersion string     `json:"plugin-version" yaml:"plugin-version"`
	Suites        []rawSuite `json:"evaluation-suites" yaml:"evaluation-suites"`
}

type rawSuite struct {
	Name      string `json:"name" yaml:"name"`
	Result    string `json:"result" yaml:"result"`
	CatalogID string `json:"catalog-id" yaml:"catalog-id"`
	Corrupted bool   `json:"corrupted-state" yaml:"corrupted-state"`
	Log       rawLog `json:"control-evaluations" yaml:"control-evaluations"`
}

type rawLog struct {
	Metadata struct {
		ID                string `json:"id" yaml:"id"`
		Description       string `json:"description" yaml:"description"`
		MappingReferences []struct {
			ID string `json:"id" yaml:"id"`
		} `json:"mapping-references" yaml:"mapping-references"`
	} `json:"metadata" yaml:"metadata"`
	Result      string           `json:"result" yaml:"result"`
	Evaluations []*rawEvaluation `json:"evaluations" yaml:"evaluations"`
}

type rawEvaluation struct {
	Name    string `json:"name" yaml:"name"`
	Result  string `json:"result" yaml:"result"`
	Message string `json:"message" yaml:"message"`
	Control struct {
		EntryID string `json:"entry-id" yaml:"entry-id"`
	} `json:"control" yaml:"control"`
	Logs []*struct {
		Requirement struct {
			EntryID string `json:"entry-id" yaml:"entry-id"`
		} `json:"requirement" yaml:"requirement"`
		Result         string `json:"result" yaml:"result"`
		Message        string `json:"message" yaml:"message"`
		Recommendation string `json:"recommendation" yaml:"recommendation"`
	} `json:"assessment-logs" yaml:"assessment-logs"`
}

// corruptedMarker is how a bare EvaluationLog, which has no corrupted-state
// field, records that a change could not be undone.
const corruptedMarker = "corrupted-state: true"

func hasCorruptedMarker(description string) bool {
	const explanation = " (an invasive change failed to revert and the target may be in a bad state)"
	status := strings.TrimSuffix(strings.TrimSpace(description), explanation)
	return status == corruptedMarker || strings.HasSuffix(status, "; "+corruptedMarker)
}

func summarizeFile(target, path string) (Target, error) {
	summary := Target{Target: target, File: path, Counts: map[string]int{}, Suites: []Suite{}}

	switch strings.ToLower(filepath.Ext(path)) {
	case ".sarif":
		return unread(target, path, "SARIF results are not summarized; use yaml, json or gemara output"), nil
	case ".xml":
		return unread(target, path, "JUnit results are not summarized; use yaml, json or gemara output"), nil
	case ".md":
		return unread(target, path, "Markdown results are not summarized; use yaml, json or gemara output"), nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return summary, fmt.Errorf("reading %s: %w", path, err)
	}
	file, err := parse(path, data)
	if err != nil {
		return summary, fmt.Errorf("parsing %s: %w", path, err)
	}

	summary.Plugin = file.PluginName
	summary.PluginVersion = file.PluginVersion
	for _, raw := range file.Suites {
		suite := summarizeSuite(raw)
		for result, n := range suite.Counts {
			summary.Counts[result] += n
		}
		summary.Suites = append(summary.Suites, suite)
	}
	summary.Result = overall(summary.Counts)
	return summary, nil
}

// parse decodes the envelope written for output yaml or json, or the list of
// EvaluationLogs written for output gemara.
func parse(path string, data []byte) (rawFile, error) {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return parseEnvelope(data, json.Unmarshal)
	}
	var logs []rawLog
	if err := yaml.Unmarshal(data, &logs); err == nil && logs != nil {
		var file rawFile
		for _, l := range logs {
			suite := rawSuite{Name: l.Metadata.ID, Result: l.Result, Log: l}
			// A bare log names its catalog only as the reference it maps to.
			if refs := l.Metadata.MappingReferences; len(refs) > 0 {
				suite.CatalogID = refs[0].ID
			}
			file.Suites = append(file.Suites, suite)
		}
		return file, nil
	}
	return parseEnvelope(data, func(data []byte, into any) error { return yaml.Unmarshal(data, into) })
}

func parseEnvelope(data []byte, decode func([]byte, any) error) (rawFile, error) {
	var file rawFile
	if err := decode(data, &file); err != nil {
		return file, err
	}
	if file.Suites == nil {
		// An explicit null is emitted for a nil suite list in JSON. Missing
		// evaluation-suites means we have no evidence this is a result file.
		var fields map[string]any
		if err := decode(data, &fields); err != nil {
			return file, err
		}
		if _, exists := fields["evaluation-suites"]; !exists {
			return file, errors.New("missing evaluation-suites in result envelope")
		}
	}
	return file, nil
}

func summarizeSuite(raw rawSuite) Suite {
	suite := Suite{
		Name:      raw.Name,
		Catalog:   raw.CatalogID,
		Result:    normalize(raw.Result),
		Corrupted: raw.Corrupted || hasCorruptedMarker(raw.Log.Metadata.Description),
		Counts:    map[string]int{},
		Controls:  []Control{},
	}
	for _, e := range raw.Log.Evaluations {
		if e == nil {
			continue
		}
		control := Control{ID: e.Control.EntryID, Name: e.Name, Result: normalize(e.Result), Message: e.Message}
		if control.ID == "" {
			control.ID = e.Name
		}
		for _, a := range e.Logs {
			if a == nil {
				continue
			}
			result := normalize(a.Result)
			if result == gemara.Passed.String() || result == gemara.NotApplicable.String() {
				continue
			}
			control.Assessments = append(control.Assessments, Assessment{
				Requirement:    a.Requirement.EntryID,
				Result:         result,
				Message:        a.Message,
				Recommendation: a.Recommendation,
			})
		}
		suite.Counts[control.Result]++
		suite.Controls = append(suite.Controls, control)
	}
	// A suite can fail the run without a control to show for it: it failed
	// before evaluating, or could not undo a change although its controls
	// passed. It is counted once, so that the counts do not pass it.
	if suite.Corrupted {
		suite.Result = gemara.Failed.String()
	}
	if suite.Result != gemara.NotRun.String() && rank(suite.Result) < rank(overall(suite.Counts)) {
		suite.Counts[suite.Result]++
	}
	return suite
}

func rank(result string) int {
	return slices.Index(order, result)
}

// normalize treats an unrecognized or empty result as Unknown, never as a pass.
func normalize(result string) string {
	if slices.Contains(order, result) {
		return result
	}
	return gemara.Unknown.String()
}

// overall is the worst result counted, or Not Run when nothing was evaluated.
// Not Applicable alone counts as passed.
func overall(counts map[string]int) string {
	for _, result := range order {
		if counts[result] == 0 {
			continue
		}
		if result == gemara.NotApplicable.String() {
			return gemara.Passed.String()
		}
		return result
	}
	return gemara.NotRun.String()
}
