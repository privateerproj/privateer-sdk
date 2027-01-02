package pluginkit

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/gemaraproj/go-gemara"
)

// markdownResults is the order results are counted and listed in: problems
// first, worst first, the way gemara ranks them when it aggregates.
var markdownResults = []gemara.Result{gemara.Failed, gemara.Unknown, gemara.NeedsReview, gemara.Passed, gemara.NotApplicable, gemara.NotRun}

// markdownProblem reports whether a result fails the run, as ExitCodeFor
// counts it.
func markdownProblem(r gemara.Result) bool {
	return r == gemara.Failed || r == gemara.Unknown || r == gemara.NeedsReview
}

// markdownSuiteResult reports a corrupted catalog as failed without changing
// its assessment result or the individual requirement results.
func markdownSuiteResult(suite *EvaluationSuite) gemara.Result {
	if suite.CorruptedState {
		return gemara.Failed
	}
	return suite.Result
}

// markdownLimit is the most bytes a summary takes, just under the 1 MiB that
// GitHub allows for one step's job summary.
const markdownLimit = 1_000_000

// markdownRow is one requirement's assessment.
type markdownRow struct {
	result gemara.Result
	text   string // the table row, rendered
	left   bool   // left out to keep the summary within its limit
}

// markdownSection is one catalog's requirements: those that fail the run,
// worst first, and the others, in catalog order.
type markdownSection struct {
	suite            *EvaluationSuite
	problems, others []*markdownRow
}

// rows is every requirement of the catalog.
func (s markdownSection) rows() []*markdownRow {
	return slices.Concat(s.problems, s.others)
}

// marshalMarkdown renders the results as GitHub flavored Markdown, short
// enough to read in a CI job summary or a pull request comment:
//
//   - the plugin, the overall result, the applicability the run used and
//     when it ran;
//   - a summary table with one row per catalog and a count per result;
//   - per catalog, a table of the requirements that fail the run (Failed,
//     Unknown and Needs Review, worst first) with the requirement's text
//     from the catalog, the message and the recommendation;
//   - the other requirements in a collapsed <details> block.
//
// Text from the plugin and the catalog is escaped, so a message cannot break
// a table, add markup or mention anyone. A summary that would be larger than
// markdownLimit leaves out requirements and ends with a note that counts them.
func (v *EvaluationOrchestrator) marshalMarkdown() []byte {
	return v.marshalMarkdownWithin(markdownLimit)
}

// marshalMarkdownWithin renders the summary in at most limit bytes. If not
// every requirement fits, it keeps the worst results first, across all
// catalogs, and leaves out each row there is no room for. The summary table
// and the headings are always written.
func (v *EvaluationOrchestrator) marshalMarkdownWithin(limit int) []byte {
	sections := make([]markdownSection, 0, len(v.Evaluation_Suites))
	for _, suite := range v.Evaluation_Suites {
		sections = append(sections, newMarkdownSection(suite))
	}
	doc := v.renderMarkdown(sections)
	if len(doc) <= limit {
		return doc
	}

	for _, section := range sections {
		for _, row := range section.rows() {
			row.left = true
		}
	}
	// The note is longest with every row left out, so this is the most the
	// document takes besides its rows.
	room := limit - len(v.renderMarkdown(sections))
	for _, result := range markdownResults {
		for _, section := range sections {
			for _, row := range section.rows() {
				if row.result == result && len(row.text) <= room {
					row.left = false
					room -= len(row.text)
				}
			}
		}
	}
	return v.renderMarkdown(sections)
}

// renderMarkdown renders the sections without the rows that are left out.
func (v *EvaluationOrchestrator) renderMarkdown(sections []markdownSection) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Results for %s\n\n", markdownText(v.ServiceName))
	plugin := v.PluginName
	if v.PluginVersion != "" {
		plugin += " " + v.PluginVersion
	}
	overall := gemara.NotRun
	for _, suite := range v.Evaluation_Suites {
		overall = gemara.UpdateAggregateResult(overall, markdownSuiteResult(suite))
	}
	fmt.Fprintf(&b, "- Plugin: %s\n- Result: **%s**\n", markdownText(plugin), overall)
	if v.config != nil && len(v.config.Policy.Applicability) > 0 {
		fmt.Fprintf(&b, "- Applicability: %s\n", markdownText(strings.Join(v.config.Policy.Applicability, ", ")))
	}
	if date := markdownDate(v.Evaluation_Suites); date != "" {
		fmt.Fprintf(&b, "- Date: %s\n", markdownText(date))
	}

	if len(sections) == 0 {
		b.WriteString("\nNo catalogs were evaluated.\n")
		return []byte(b.String())
	}

	header := []string{"Catalog", "Result", "Requirements"}
	align := []string{"---", "---", "---:"}
	for _, r := range markdownResults {
		header = append(header, r.String())
		align = append(align, "---:")
	}
	b.WriteString("\n")
	b.WriteString(markdownTableRow(header...))
	b.WriteString(markdownTableRow(align...))
	left, leftProblems := 0, 0
	for _, section := range sections {
		rows := section.rows()
		cells := []string{markdownCell(section.suite.CatalogId), markdownSuiteResult(section.suite).String(), strconv.Itoa(len(rows))}
		for _, r := range markdownResults {
			n := 0
			for _, row := range rows {
				if row.result == r {
					n++
				}
			}
			cells = append(cells, strconv.Itoa(n))
		}
		b.WriteString(markdownTableRow(cells...))
		for _, row := range rows {
			if row.left {
				left++
				if markdownProblem(row.result) {
					leftProblems++
				}
			}
		}
	}

	for _, section := range sections {
		writeMarkdownSection(&b, section)
	}
	if left > 0 {
		fmt.Fprintf(&b, "\n> **Note:** requirements left out to keep this summary within GitHub's 1 MiB limit: %d, of which %d need attention. This file is only a summary; run with output `yaml` or `json` to write a file with every result.\n", left, leftProblems)
	}
	return []byte(b.String())
}

// newMarkdownSection sorts and renders a catalog's requirements, skipping nil
// entries. A control is named by its id, or by its name when it has none.
func newMarkdownSection(suite *EvaluationSuite) markdownSection {
	section := markdownSection{suite: suite}
	texts := requirementTexts(suite.catalog)
	for _, eval := range suite.EvaluationLog.Evaluations {
		if eval == nil {
			continue
		}
		control := eval.Control.EntryId
		if control == "" {
			control = eval.Name
		}
		for _, log := range eval.AssessmentLogs {
			if log == nil {
				continue
			}
			requirement := markdownCell(log.Requirement.EntryId)
			if !markdownProblem(log.Result) {
				section.others = append(section.others, &markdownRow{result: log.Result,
					text: markdownTableRow(log.Result.String(), markdownCell(control), requirement, markdownCell(log.Message))})
				continue
			}
			// The requirement's text goes under its id, so a reader sees what
			// was asked without opening the catalog.
			if text := markdownCell(texts[requirementKey{eval.Control.EntryId, log.Requirement.EntryId}]); text != "" {
				requirement += "<br>" + text
			}
			section.problems = append(section.problems, &markdownRow{result: log.Result,
				text: markdownTableRow(log.Result.String(), markdownCell(control), requirement, markdownCell(log.Message), markdownCell(log.Recommendation))})
		}
	}
	// Worst first; a stable sort keeps the catalog's order within a result.
	rank := func(r gemara.Result) int { return slices.Index(markdownResults, r) }
	slices.SortStableFunc(section.problems, func(x, y *markdownRow) int { return rank(x.result) - rank(y.result) })
	return section
}

// writeMarkdownSection writes one catalog's section. Its headings count every
// requirement, including those left out of the tables.
func writeMarkdownSection(b *strings.Builder, section markdownSection) {
	suite := section.suite
	fmt.Fprintf(b, "\n## %s: %s\n", markdownText(suite.CatalogId), markdownSuiteResult(suite))
	if suite.CorruptedState {
		b.WriteString("\n> **Warning:** an invasive change failed to apply or revert, and the target may be in a bad state.\n")
	}

	switch {
	case suite.skipReason != "":
		// Nothing ran, so "no requirement failed" would be misleading.
		fmt.Fprintf(b, "\n**This catalog was not evaluated:** %s.\n", suite.skipReason)
	case len(section.problems) > 0:
		fmt.Fprintf(b, "\n### Needs attention (%d)\n\n", len(section.problems))
		b.WriteString(markdownTableRow("Result", "Control", "Requirement", "Message", "Recommendation"))
		b.WriteString(markdownTableRow("---", "---", "---", "---", "---"))
		writeMarkdownRows(b, section.problems)
	case markdownProblem(suite.Result):
		// The catalog fails the run, but no requirement shows why: it could not
		// run, or was interrupted.
		b.WriteString("\n**This catalog did not finish evaluating.** See the plugin's log for the cause.\n")
	default:
		b.WriteString("\nNo requirement failed or needs review.\n")
	}

	if len(section.others) == 0 {
		return
	}
	// The blank lines around the table let GitHub render Markdown inside the
	// HTML block.
	fmt.Fprintf(b, "\n<details>\n<summary>Other requirements (%d)</summary>\n\n", len(section.others))
	b.WriteString(markdownTableRow("Result", "Control", "Requirement", "Message"))
	b.WriteString(markdownTableRow("---", "---", "---", "---"))
	writeMarkdownRows(b, section.others)
	b.WriteString("\n</details>\n")
}

// writeMarkdownRows writes the rows that are not left out.
func writeMarkdownRows(b *strings.Builder, rows []*markdownRow) {
	for _, row := range rows {
		if !row.left {
			b.WriteString(row.text)
		}
	}
}

// markdownDate is when the run evaluated its first catalog, from that
// evaluation log's date, or "" when no catalog has one.
func markdownDate(suites []*EvaluationSuite) string {
	for _, suite := range suites {
		if date := suite.EvaluationLog.Metadata.Date; date != "" {
			return string(date)
		}
	}
	return ""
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

// markdownTableRow renders one table row of cells that are already escaped.
// An empty cell is written as "| |", not "|  |".
func markdownTableRow(cells ...string) string {
	var b strings.Builder
	b.WriteString("|")
	for _, cell := range cells {
		if cell != "" {
			b.WriteString(" " + cell)
		}
		b.WriteString(" |")
	}
	b.WriteString("\n")
	return b.String()
}

// markdownEscaper escapes text so it renders as written. Every place the
// SDK puts text (a table cell, a heading after its marker, the end of a line)
// is inline, so only characters that act inline are escaped: the ones HTML
// gives meaning to become entities, and the Markdown ones get a backslash,
// which GitHub flavored Markdown allows before any ASCII punctuation. Inside
// a table an escaped pipe does not end the cell. Dollar signs are escaped
// because GitHub renders $...$ as math.
var markdownEscaper = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;",
	`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
	"|", `\|`, "~", `\~`, "$", `\$`,
)

// markdownReference matches what GitHub turns into a mention or a link to an
// issue: an @ that no letter, digit or underscore comes before, and the # or -
// before a number, as in owner/repo#1 and GH-1. It also matches the start of an
// ftp address. GitHub shows the escapes in one as they are, and its links leave
// out ftp addresses but not the mentions in them.
var markdownReference = regexp.MustCompile(`\B@|#[0-9]|(?i:\bGH-[0-9]|ftp:/)`)

// markdownAddress matches what can be a web address, up to a space or an angle
// bracket. GitHub also links a www. address after an underscore, which is then
// part of the match.
var markdownAddress = regexp.MustCompile(`(?:(?i:https?://)|\bwww\.|_www\.)[^\s\p{Z}<>]+`)

// markdownAddressEscaper escapes an address inside <...>, where backslashes do
// not escape, but entities do.
var markdownAddressEscaper = strings.NewReplacer("&", "&amp;", "|", "&#124;", `\`, "&#92;", "$", "&#36;")

// markdownEscape escapes s and links the web addresses in it. GitHub would also
// link a bare address, but with the escapes as part of it. An explicit link
// keeps the address as it is, and GitHub does not look for mentions or issue
// references inside one.
func markdownEscape(s string) string {
	var b strings.Builder
	for {
		loc := markdownAddress.FindStringIndex(s)
		if loc == nil {
			b.WriteString(markdownEscapeText(s))
			return b.String()
		}
		if s[loc[0]] == '_' {
			loc[0]++
		}
		address := trimMarkdownAddress(s[loc[0]:loc[1]])
		before := markdownEscapeText(s[:loc[0]])
		if strings.HasSuffix(before, "!") { // which would make the link an image
			before = before[:len(before)-1] + `\!`
		}
		b.WriteString(before)
		switch {
		case strings.Contains(address, "://") && !strings.HasPrefix(address, "www."):
			fmt.Fprintf(&b, "<%s>", markdownAddressEscaper.Replace(address))
		case strings.HasPrefix(address, "www."):
			fmt.Fprintf(&b, "[%s](<http://%s>)", markdownEscapeText(address), markdownAddressEscaper.Replace(address))
		default: // nothing but punctuation follows the www.
			b.WriteString(markdownEscapeText(address))
		}
		s = s[loc[0]+len(address):]
	}
}

// trimMarkdownAddress drops what ends the sentence around an address rather
// than the address: punctuation, and a closing bracket that the address does
// not open.
func trimMarkdownAddress(address string) string {
	// How many more closing brackets than opening ones there are.
	round := strings.Count(address, ")") - strings.Count(address, "(")
	square := strings.Count(address, "]") - strings.Count(address, "[")
	return strings.TrimRightFunc(address, func(last rune) bool {
		switch {
		case last == ')' && round > 0:
			round--
		case last == ']' && square > 0:
			square--
		default:
			return strings.ContainsRune(".,:;!?*_~'\"", last)
		}
		return true
	})
}

// markdownEscapeText escapes text without web addresses and breaks up mentions
// and issue references, which would notify people or link to the issue from a
// pull request comment. GitHub looks for them after it decodes entities and
// backslashes, so escaping the @ or # is not enough. A zero-width space after
// it is.
func markdownEscapeText(s string) string {
	return markdownReference.ReplaceAllStringFunc(markdownEscaper.Replace(s), func(ref string) string {
		if ref == "@" {
			return ref + "&#8203;"
		}
		last := len(ref) - 1
		return ref[:last] + "&#8203;" + ref[last:]
	})
}

// markdownText escapes s for a line of Markdown. Line breaks become spaces.
func markdownText(s string) string {
	return markdownEscape(strings.Join(markdownLines(s), " "))
}

// markdownCell escapes s for a table cell. A cell must stay on one line, so
// line breaks become <br>.
func markdownCell(s string) string {
	lines := markdownLines(s)
	for i, line := range lines {
		lines[i] = markdownEscape(line)
	}
	return strings.Join(lines, "<br>")
}

// markdownLines splits s into lines, trimming each and dropping the blank
// ones, which would end a table row or a paragraph. It also drops control and
// format characters other than tabs, such as bidirectional overrides and
// zero-width spaces, which can make text show as something else.
func markdownLines(s string) []string {
	var lines []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if r != '\t' && unicode.In(r, unicode.Cc, unicode.Cf) {
				return -1
			}
			return r
		}, line))
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
