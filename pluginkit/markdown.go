package pluginkit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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

// markdownRow is one requirement's assessment, with the control it belongs to.
type markdownRow struct {
	control string
	log     *gemara.AssessmentLog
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
// a table or add markup.
func (v *EvaluationOrchestrator) marshalMarkdown() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Results for %s\n\n", markdownText(v.ServiceName))
	plugin := v.PluginName
	if v.PluginVersion != "" {
		plugin += " " + v.PluginVersion
	}
	overall := gemara.NotRun
	for _, suite := range v.Evaluation_Suites {
		overall = gemara.UpdateAggregateResult(overall, suite.Result)
	}
	fmt.Fprintf(&b, "- Plugin: %s\n- Result: **%s**\n", markdownText(plugin), overall)
	if v.config != nil && len(v.config.Policy.Applicability) > 0 {
		fmt.Fprintf(&b, "- Applicability: %s\n", markdownText(strings.Join(v.config.Policy.Applicability, ", ")))
	}
	if date := markdownDate(v.Evaluation_Suites); date != "" {
		fmt.Fprintf(&b, "- Date: %s\n", markdownText(date))
	}

	if len(v.Evaluation_Suites) == 0 {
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
	writeMarkdownRow(&b, header...)
	writeMarkdownRow(&b, align...)
	for _, suite := range v.Evaluation_Suites {
		rows := markdownRows(suite)
		cells := []string{markdownCell(suite.CatalogId), suite.Result.String(), strconv.Itoa(len(rows))}
		for _, r := range markdownResults {
			n := 0
			for _, row := range rows {
				if row.log.Result == r {
					n++
				}
			}
			cells = append(cells, strconv.Itoa(n))
		}
		writeMarkdownRow(&b, cells...)
	}

	for _, suite := range v.Evaluation_Suites {
		writeMarkdownSuite(&b, suite)
	}
	return []byte(b.String())
}

// writeMarkdownSuite writes one catalog's section.
func writeMarkdownSuite(b *strings.Builder, suite *EvaluationSuite) {
	fmt.Fprintf(b, "\n## %s: %s\n", markdownText(suite.CatalogId), suite.Result)
	if suite.CorruptedState {
		b.WriteString("\n> **Warning:** an invasive change failed to apply or revert, and the target may be in a bad state.\n")
	}

	var problems, others []markdownRow
	for _, row := range markdownRows(suite) {
		if markdownProblem(row.log.Result) {
			problems = append(problems, row)
		} else {
			others = append(others, row)
		}
	}
	// Worst first; a stable sort keeps the catalog's order within a result.
	rank := func(r gemara.Result) int { return slices.Index(markdownResults, r) }
	slices.SortStableFunc(problems, func(x, y markdownRow) int { return rank(x.log.Result) - rank(y.log.Result) })

	texts := requirementTexts(suite.catalog)
	if len(problems) == 0 {
		b.WriteString("\nNo requirement failed or needs review.\n")
	} else {
		fmt.Fprintf(b, "\n### Needs attention (%d)\n\n", len(problems))
		writeMarkdownRow(b, "Result", "Control", "Requirement", "Message", "Recommendation")
		writeMarkdownRow(b, "---", "---", "---", "---", "---")
		for _, row := range problems {
			// The requirement's text goes under its id, so a reader sees what
			// was asked without opening the catalog.
			requirement := markdownCell(row.log.Requirement.EntryId)
			if text := markdownCell(texts[row.log.Requirement.EntryId]); text != "" {
				requirement += "<br>" + text
			}
			writeMarkdownRow(b, row.log.Result.String(), markdownCell(row.control), requirement,
				markdownCell(row.log.Message), markdownCell(row.log.Recommendation))
		}
	}

	if len(others) == 0 {
		return
	}
	// The blank lines around the table let GitHub render Markdown inside the
	// HTML block.
	fmt.Fprintf(b, "\n<details>\n<summary>Other requirements (%d)</summary>\n\n", len(others))
	writeMarkdownRow(b, "Result", "Control", "Requirement", "Message")
	writeMarkdownRow(b, "---", "---", "---", "---")
	for _, row := range others {
		writeMarkdownRow(b, row.log.Result.String(), markdownCell(row.control), markdownCell(row.log.Requirement.EntryId), markdownCell(row.log.Message))
	}
	b.WriteString("\n</details>\n")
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

// requirementTexts maps each requirement id in catalog to its text. The
// catalog is the suite's, with imports resolved; it is nil for a suite that
// never ran.
func requirementTexts(catalog *gemara.ControlCatalog) map[string]string {
	texts := map[string]string{}
	if catalog == nil {
		return texts
	}
	for _, control := range catalog.Controls {
		for _, req := range control.AssessmentRequirements {
			texts[req.Id] = req.Text
		}
	}
	return texts
}

// writeMarkdownRow writes one table row of cells that are already escaped.
// An empty cell is written as "| |", not "|  |".
func writeMarkdownRow(b *strings.Builder, cells ...string) {
	b.WriteString("|")
	for _, cell := range cells {
		if cell != "" {
			b.WriteString(" " + cell)
		}
		b.WriteString(" |")
	}
	b.WriteString("\n")
}

// markdownRows lists a suite's assessments in catalog order, skipping nil
// entries. A control is named by its id, or by its name when it has none.
func markdownRows(suite *EvaluationSuite) []markdownRow {
	var rows []markdownRow
	for _, eval := range suite.EvaluationLog.Evaluations {
		if eval == nil {
			continue
		}
		control := eval.Control.EntryId
		if control == "" {
			control = eval.Name
		}
		for _, log := range eval.AssessmentLogs {
			if log != nil {
				rows = append(rows, markdownRow{control: control, log: log})
			}
		}
	}
	return rows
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

// markdownText escapes s for a line of Markdown. Line breaks become spaces.
func markdownText(s string) string {
	return markdownEscaper.Replace(strings.Join(markdownLines(s), " "))
}

// markdownCell escapes s for a table cell. A cell must stay on one line, so
// line breaks become <br>.
func markdownCell(s string) string {
	lines := markdownLines(s)
	for i, line := range lines {
		lines[i] = markdownEscaper.Replace(line)
	}
	return strings.Join(lines, "<br>")
}

// markdownLines splits s into lines, trimming each and dropping the blank
// ones, which would end a table row or a paragraph.
func markdownLines(s string) []string {
	var lines []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
