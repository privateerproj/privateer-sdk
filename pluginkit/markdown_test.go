package pluginkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/shared"
)

// mdResults is every gemara result.
var mdResults = []gemara.Result{gemara.NotRun, gemara.Passed, gemara.Failed, gemara.NeedsReview, gemara.NotApplicable, gemara.Unknown}

// mdReq is one requirement in a Markdown fixture.
type mdReq struct {
	control, requirement string
	result               gemara.Result
	message              string
}

// mdFixture builds an orchestrator with one suite per catalog, in order, the
// way Mobilize leaves it.
func mdFixture(suites map[string][]mdReq, order ...string) *EvaluationOrchestrator {
	o := &EvaluationOrchestrator{ServiceName: "my-service", PluginName: "my-plugin", PluginVersion: "1.2.3"}
	for _, catalog := range order {
		suite := &EvaluationSuite{CatalogId: catalog}
		byControl := map[string]*gemara.ControlEvaluation{}
		for _, r := range suites[catalog] {
			eval, ok := byControl[r.control]
			if !ok {
				eval = &gemara.ControlEvaluation{Name: r.control + " name", Control: gemara.EntryMapping{EntryId: r.control}}
				byControl[r.control] = eval
				suite.EvaluationLog.Evaluations = append(suite.EvaluationLog.Evaluations, eval)
			}
			eval.AssessmentLogs = append(eval.AssessmentLogs, &gemara.AssessmentLog{
				Requirement: gemara.EntryMapping{EntryId: r.requirement},
				Result:      r.result,
				Message:     r.message,
			})
			suite.Result = gemara.UpdateAggregateResult(suite.Result, r.result)
		}
		o.Evaluation_Suites = append(o.Evaluation_Suites, suite)
	}
	return o
}

// splitRow splits a Markdown table row into its cells, the way GitHub does:
// a pipe ends a cell unless a backslash escapes it. It returns nil for a
// line that is not a row.
func splitRow(line string) []string {
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") || strings.HasSuffix(line, `\|`) {
		return nil
	}
	var cells []string
	var cell strings.Builder
	for i := 1; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line):
			cell.WriteByte(line[i])
			cell.WriteByte(line[i+1])
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
		default:
			cell.WriteByte(line[i])
		}
	}
	return cells
}

// mdTables returns each table in a document as its rows of cells, header and
// delimiter row included, and fails the test when a row's cell count differs
// from its header's.
func mdTables(t *testing.T, doc string) [][][]string {
	t.Helper()
	var tables [][][]string
	var current [][]string
	for _, line := range strings.Split(doc, "\n") {
		cells := splitRow(line)
		if cells == nil {
			if current != nil {
				tables = append(tables, current)
				current = nil
			}
			continue
		}
		if current != nil && len(cells) != len(current[0]) {
			t.Errorf("row has %d cells, its header %d:\n%s", len(cells), len(current[0]), line)
		}
		current = append(current, cells)
	}
	if current != nil {
		tables = append(tables, current)
	}
	return tables
}

// mdUnescape reverses markdownCell: it is what a reader sees. An unescaped
// angle bracket or square bracket can only belong to a line break or a link.
func mdUnescape(s string) string {
	entities := strings.NewReplacer("&#8203;", "", "&lt;", "<", "&gt;", ">", "&amp;", "&", "&#124;", "|", "&#92;", `\`, "&#36;", "$")
	var b, text strings.Builder
	flush := func() { b.WriteString(entities.Replace(text.String())); text.Reset() }
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			i++
			text.WriteByte(s[i])
		case strings.HasPrefix(s[i:], "<br>"):
			flush()
			b.WriteByte('\n')
			i += len("<br>") - 1
		case s[i] == '<': // <address>
			flush()
			end := i + strings.IndexByte(s[i:], '>')
			b.WriteString(entities.Replace(s[i+1 : end]))
			i = end
		case s[i] == '[':
		case strings.HasPrefix(s[i:], "](<"): // the target of a www. link
			i += strings.Index(s[i:], ">)") + 1
		default:
			text.WriteByte(s[i])
		}
	}
	flush()
	return b.String()
}

// mdLink matches the links markdownCell writes.
var mdLink = regexp.MustCompile(`<(?i:https?)://[^<>]*>|\[[^<>]*?\]\(<http://www\.[^<>]*>\)`)

// mdNormalize is s as a cell shows it: trimmed lines, blank ones dropped.
func mdNormalize(s string) string {
	return strings.Join(markdownLines(s), "\n")
}

func TestMarkdownCell(t *testing.T) {
	for in, want := range map[string]string{
		"plain text":                       "plain text",
		"CCC.ObjStor.CN01.AR01":            "CCC.ObjStor.CN01.AR01",
		"a | b":                            `a \| b`,
		`back\slash`:                       `back\\slash`,
		"*bold* _em_ `code` ~strike~":      "\\*bold\\* \\_em\\_ \\`code\\` \\~strike\\~",
		"[link](http://x)":                 `\[link\](<http://x>)`,
		"<script>alert(1)</script> & co":   "&lt;script&gt;alert(1)&lt;/script&gt; &amp; co",
		"costs $5 and $6":                  `costs \$5 and \$6`,
		"one\ntwo":                         "one<br>two",
		"one\r\ntwo\rthree":                "one<br>two<br>three",
		"  padded  \n\n\n  lines  \n":      "padded<br>lines",
		"one\n   \t \ntwo":                 "one<br>two",
		"":                                 "",
		"# not a heading - or a list. +=!": "# not a heading - or a list. +=!",
		// Mentions and issue references get a zero-width space.
		"@user and (@org/team), @@user":       "@&#8203;user and (@&#8203;org/team), @&#8203;@&#8203;user",
		"*@user -@user é@user":                "\\*@&#8203;user -@&#8203;user é@&#8203;user",
		"owner/repo#12, #3, GH-4 and gh-5":    "owner/repo#&#8203;12, #&#8203;3, GH-&#8203;4 and gh-&#8203;5",
		"a@example.com pkg@v1.2.3 C# #a HGH-": "a@example.com pkg@v1.2.3 C# #a HGH-",
		// Web addresses are links that keep every character.
		"see https://www.npmjs.com/package/@scope/name.":           "see <https://www.npmjs.com/package/@scope/name>.",
		"(https://example.com/guide#3), @user":                     "(<https://example.com/guide#3>), @&#8203;user",
		"HTTP://x.dev/a_b*c?d=1&e=2|f\\g$h":                        "<HTTP://x.dev/a_b*c?d=1&amp;e=2&#124;f&#92;g&#36;h>",
		"https://x.dev/a_(b) https://x.dev/[c]] <https://x.dev/d>": `<https://x.dev/a_(b)> <https://x.dev/[c]>\] &lt;<https://x.dev/d>&gt;`,
		"(https://x.dev/a_(b)) [https://x.dev/[c]]":                `(<https://x.dev/a_(b)>) \[<https://x.dev/[c]>\]`,
		"www.x.dev/a_b/@c#1!":                                      `[www.x.dev/a\_b/@&#8203;c#&#8203;1](<http://www.x.dev/a_b/@c#1>)!`,
		"www.x.dev/?to=https://y.dev":                              "[www.x.dev/?to=https://y.dev](<http://www.x.dev/?to=https://y.dev>)",
		"www... and awww.x and https:// @user":                     "www... and awww.x and https:// @&#8203;user",
		"foo_www.x.dev/a_b/@c#3 __www.x.dev foo_http://x.dev/@c":   `foo\_[www.x.dev/a\_b/@&#8203;c#&#8203;3](<http://www.x.dev/a_b/@c#3>) \_\_[www.x.dev](<http://www.x.dev>) foo\_<http://x.dev/@c>`,
		"!www.x.dev/a.png":                                         `\![www.x.dev/a.png](<http://www.x.dev/a.png>)`,
		"ftp://x.dev/a_b/@c#3 FTP://www.x.dev":                     `ftp:&#8203;//x.dev/a\_b/@&#8203;c#&#8203;3 FTP:&#8203;//[www.x.dev](<http://www.x.dev>)`,
		"https://x.dev/a\nhttps://x.dev/b":                         "<https://x.dev/a><br><https://x.dev/b>",
		// Control and format characters are dropped, tabs are kept.
		"abc\u202edef\u200b\ufeff\x1b[31m\x00\tg": "abcdef\\[31m\tg",
		"@\u200buser \x07\n\u200b\n ok":           "@&#8203;user<br>ok",
	} {
		if got := markdownCell(in); got != want {
			t.Errorf("markdownCell(%q) = %q, want %q", in, got, want)
		}
	}
}

// Dropping the brackets after an address takes time in line with its length. If
// it did not, this would take minutes.
func TestMarkdownCell_LongAddress(t *testing.T) {
	brackets := strings.Repeat(")", 1_000_000)
	if got := markdownCell("https://x.dev/a" + brackets); got != "<https://x.dev/a>"+brackets {
		t.Errorf("got %d bytes starting with %.40q", len(got), got)
	}
}

func TestMarkdownText(t *testing.T) {
	if got := markdownText("my | repo\n<b>"); got != `my \| repo &lt;b&gt;` {
		t.Errorf("markdownText = %q", got)
	}
}

func TestMarkdownCell_RoundTrips(t *testing.T) {
	for _, s := range []string{"a|b", `\|`, `\\|`, "&lt;", "<br>", "x\ny", "*_`[]~$&<>\\", "\t tab \t"} {
		cell := markdownCell(s)
		if got := mdUnescape(cell); got != mdNormalize(s) {
			t.Errorf("%q -> %q reads back as %q, want %q", s, cell, got, mdNormalize(s))
		}
	}
}

// FuzzMarkdownCell checks that any text stays in one cell of one row, adds
// no HTML, and reads back as written.
func FuzzMarkdownCell(f *testing.F) {
	for _, seed := range []string{"", "a|b", `\|`, "x\ny", "<br>", "&amp;", "`|`", "\\", "| | |", "\r\n\r\n", "@user", "@@a", "https://x.dev/@a_b?c&d|e\\f", "www.x.dev/@a", "a_www.x.dev/b_c", "ftp://x.dev/a_b", "!www.x.dev", "www.a![b", "!!www.a", "!\nwww.a", "www..", "(https://a)", "o/r#1", "GH-1", "&#8203;", "a\u202eb"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		cell := markdownCell(s)
		if strings.ContainsAny(cell, "\r\n") {
			t.Fatalf("cell %q spans lines", cell)
		}
		if strings.Contains(mdLink.ReplaceAllString(strings.ReplaceAll(cell, "<br>", ""), ""), "<") {
			t.Fatalf("cell %q holds raw HTML", cell)
		}
		// A [ after an unescaped ! starts an image, except inside <...>.
		if strings.Contains(regexp.MustCompile(`<[^<>]*>|\\!`).ReplaceAllString(cell, " "), "![") {
			t.Fatalf("cell %q holds an image", cell)
		}
		row := "| x | " + cell + " | y |"
		if cells := splitRow(row); len(cells) != 3 || cells[0] != "x" || cells[2] != "y" {
			t.Fatalf("text %q splits the row into %q", s, cells)
		}
		if i := strings.IndexFunc(cell, func(r rune) bool { return r != '\t' && unicode.In(r, unicode.Cc, unicode.Cf) }); i >= 0 {
			t.Fatalf("cell %q keeps an invisible character at %d", cell, i)
		}
		// What GitHub sees outside links once it has decoded the cell.
		shown := mdUnescape(strings.ReplaceAll(mdLink.ReplaceAllString(cell, " "), "&#8203;", "\u200b"))
		if ref := regexp.MustCompile(`(^|[^0-9A-Za-z_])@[0-9A-Za-z]|#[0-9]|(?i)\bgh-[0-9]`).FindString(shown); ref != "" {
			t.Fatalf("cell %q shows the reference %q", cell, ref)
		}
		if got := mdUnescape(cell); got != mdNormalize(s) {
			t.Fatalf("%q reads back as %q, want %q", s, got, mdNormalize(s))
		}
	})
}

func TestMarshalMarkdown_Summary(t *testing.T) {
	var reqs []mdReq
	for _, r := range mdResults {
		reqs = append(reqs, mdReq{"C01", "TR-" + r.String(), r, ""})
	}
	reqs = append(reqs, mdReq{"C02", "TR-Failed-2", gemara.Failed, ""})
	o := mdFixture(map[string][]mdReq{"cat-a": reqs, "cat-b": {{"B01", "B01.TR01", gemara.Passed, ""}}}, "cat-a", "cat-b")
	doc := string(o.marshalMarkdown())
	tables := mdTables(t, doc)
	summary := tables[0]
	wantHeader := []string{"Catalog", "Result", "Requirements", "Failed", "Unknown", "Needs Review", "Passed", "Not Applicable", "Not Run"}
	if !slices.Equal(summary[0], wantHeader) {
		t.Errorf("summary header = %q", summary[0])
	}
	if want := []string{"cat-a", "Failed", "7", "2", "1", "1", "1", "1", "1"}; !slices.Equal(summary[2], want) {
		t.Errorf("cat-a row = %q, want %q", summary[2], want)
	}
	if want := []string{"cat-b", "Passed", "1", "0", "0", "0", "1", "0", "0"}; !slices.Equal(summary[3], want) {
		t.Errorf("cat-b row = %q, want %q", summary[3], want)
	}
	if !strings.Contains(doc, "- Plugin: my-plugin 1.2.3\n- Result: **Failed**\n") {
		t.Errorf("header lines:\n%s", doc)
	}
	if !strings.HasPrefix(doc, "# Results for my-service\n") {
		t.Errorf("title:\n%s", doc)
	}
}

func TestMarshalMarkdown_OverallResult(t *testing.T) {
	for _, tc := range []struct {
		results []gemara.Result
		want    gemara.Result
	}{
		{[]gemara.Result{gemara.Passed, gemara.Passed}, gemara.Passed},
		{[]gemara.Result{gemara.Passed, gemara.NeedsReview}, gemara.NeedsReview},
		{[]gemara.Result{gemara.NeedsReview, gemara.Unknown}, gemara.Unknown},
		{[]gemara.Result{gemara.Unknown, gemara.Failed, gemara.Passed}, gemara.Failed},
		{[]gemara.Result{gemara.NotApplicable, gemara.NotRun}, gemara.NotApplicable},
	} {
		o := &EvaluationOrchestrator{}
		want := gemara.NotRun
		for i, r := range tc.results {
			o.Evaluation_Suites = append(o.Evaluation_Suites, &EvaluationSuite{CatalogId: "c" + string(rune('a'+i)), Result: r})
			want = gemara.UpdateAggregateResult(want, r)
		}
		if want != tc.want {
			t.Fatalf("gemara aggregates %v to %v, the table says %v", tc.results, want, tc.want)
		}
		if doc := string(o.marshalMarkdown()); !strings.Contains(doc, "- Result: **"+tc.want.String()+"**\n") {
			t.Errorf("%v: want overall %v:\n%s", tc.results, tc.want, doc)
		}
	}
}

func TestMarshalMarkdown_NeedsAttentionOrder(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"cat": {
		{"C01", "R1", gemara.NeedsReview, "review one"},
		{"C01", "R2", gemara.Passed, "fine"},
		{"C02", "R3", gemara.Failed, "fail one"},
		{"C02", "R4", gemara.Unknown, "unknown one"},
		{"C03", "R5", gemara.Failed, "fail two"},
		{"C03", "R6", gemara.NeedsReview, "review two"},
		{"C03", "R7", gemara.NotApplicable, "n/a"},
	}}, "cat")
	doc := string(o.marshalMarkdown())
	tables := mdTables(t, doc)
	if len(tables) != 3 {
		t.Fatalf("want summary, needs attention and other tables, got %d:\n%s", len(tables), doc)
	}
	var got []string
	for _, row := range tables[1][2:] {
		got = append(got, row[0]+":"+row[2])
	}
	want := []string{"Failed:R3", "Failed:R5", "Unknown:R4", "Needs Review:R1", "Needs Review:R6"}
	if !slices.Equal(got, want) {
		t.Errorf("needs attention = %v, want %v", got, want)
	}
	got = nil
	for _, row := range tables[2][2:] {
		got = append(got, row[0]+":"+row[2])
	}
	if want := []string{"Passed:R2", "Not Applicable:R7"}; !slices.Equal(got, want) {
		t.Errorf("other requirements keep catalog order: %v, want %v", got, want)
	}
	if !strings.Contains(doc, "### Needs attention (5)\n") || !strings.Contains(doc, "<summary>Other requirements (2)</summary>") {
		t.Errorf("section counts:\n%s", doc)
	}
	if tables[1][0][4] != "Recommendation" || len(tables[2][0]) != 4 {
		t.Errorf("only the needs attention table has a recommendation column: %q / %q", tables[1][0], tables[2][0])
	}
}

func TestMarshalMarkdown_Sections(t *testing.T) {
	t.Run("all passing", func(t *testing.T) {
		doc := string(mdFixture(map[string][]mdReq{"cat": {{"C01", "R1", gemara.Passed, ""}}}, "cat").marshalMarkdown())
		if !strings.Contains(doc, "\n## cat: Passed\n\nNo requirement failed or needs review.\n") || strings.Contains(doc, "Needs attention") {
			t.Errorf("a passing catalog:\n%s", doc)
		}
	})
	t.Run("all failing", func(t *testing.T) {
		doc := string(mdFixture(map[string][]mdReq{"cat": {{"C01", "R1", gemara.Failed, ""}}}, "cat").marshalMarkdown())
		if strings.Contains(doc, "<details>") || strings.Contains(doc, "No requirement failed") {
			t.Errorf("a catalog with only problems has a details block or the all-clear:\n%s", doc)
		}
	})
	t.Run("no requirements", func(t *testing.T) {
		doc := string(mdFixture(map[string][]mdReq{"cat": nil}, "cat").marshalMarkdown())
		if !strings.Contains(doc, "| cat | Not Run | 0 | 0 | 0 | 0 | 0 | 0 | 0 |") {
			t.Errorf("an empty catalog:\n%s", doc)
		}
	})
	t.Run("corrupted", func(t *testing.T) {
		o := mdFixture(map[string][]mdReq{"a": {{"C01", "R1", gemara.Passed, ""}}, "b": {{"C01", "R1", gemara.Passed, ""}}}, "a", "b")
		o.Evaluation_Suites[0].CorruptedState = true
		doc := string(o.marshalMarkdown())
		if strings.Count(doc, "> **Warning:**") != 1 || strings.Index(doc, "> **Warning:**") > strings.Index(doc, "## b:") {
			t.Errorf("want one warning, under catalog a:\n%s", doc)
		}
	})
	t.Run("no catalogs", func(t *testing.T) {
		doc := string((&EvaluationOrchestrator{ServiceName: "svc", PluginName: "p"}).marshalMarkdown())
		want := "# Results for svc\n\n- Plugin: p\n- Result: **Not Run**\n\nNo catalogs were evaluated.\n"
		if doc != want {
			t.Errorf("document:\n%q\nwant:\n%q", doc, want)
		}
	})
	t.Run("nil entries and controls without an id", func(t *testing.T) {
		o := mdFixture(map[string][]mdReq{"cat": {{"C01", "R1", gemara.Failed, ""}}}, "cat")
		o.Evaluation_Suites[0].EvaluationLog.Evaluations = append(o.Evaluation_Suites[0].EvaluationLog.Evaluations,
			nil,
			&gemara.ControlEvaluation{Name: "Named Control", AssessmentLogs: []*gemara.AssessmentLog{nil, {Requirement: gemara.EntryMapping{EntryId: "R2"}, Result: gemara.Failed}}},
		)
		tables := mdTables(t, string(o.marshalMarkdown()))
		if tables[0][2][2] != "2" || len(tables[1]) != 4 || tables[1][3][1] != "Named Control" {
			t.Errorf("tables = %q", tables)
		}
	})
}

func TestMarshalMarkdown_CorruptedSuiteDoesNotReportPass(t *testing.T) {
	o := mdFixture(map[string][]mdReq{
		"cat": {{"C01", "R1", gemara.Passed, "assessment passed"}},
	}, "cat")
	// A failed revert happens after the assessments have set Result to Passed.
	o.Evaluation_Suites[0].CorruptedState = true

	doc := string(o.marshalMarkdown())
	for _, want := range []string{
		"- Result: **Failed**",
		"| cat | Failed |",
		"## cat: Failed",
		"> **Warning:** an invasive change failed to apply or revert",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("corrupted suite summary is missing %q:\n%s", want, doc)
		}
	}
}

func TestMarshalMarkdown_CorruptedLastCatalogKeepsAssessmentCounts(t *testing.T) {
	o := mdFixture(map[string][]mdReq{
		"a": {{"C01", "R1", gemara.Passed, "first passed"}},
		"b": {{"C01", "R1", gemara.Passed, "second passed"}},
	}, "a", "b")
	o.Evaluation_Suites[1].CorruptedState = true

	doc := string(o.marshalMarkdown())
	if !strings.Contains(doc, "- Result: **Failed**") ||
		!strings.Contains(doc, "## a: Passed") || !strings.Contains(doc, "## b: Failed") {
		t.Errorf("overall and catalog headings disagree with corruption:\n%s", doc)
	}
	tables := mdTables(t, doc)
	if len(tables) == 0 || len(tables[0]) != 4 {
		t.Fatalf("want a summary with two catalogs:\n%s", doc)
	}
	for i, want := range [][]string{
		{"a", "Passed", "1", "0", "0", "0", "1", "0", "0"},
		{"b", "Failed", "1", "0", "0", "0", "1", "0", "0"},
	} {
		if got := tables[0][i+2]; !slices.Equal(got, want) {
			t.Errorf("catalog row %d = %q, want %q", i, got, want)
		}
	}
	if strings.Count(doc, "> **Warning:**") != 1 ||
		!strings.Contains(doc, "## b: Failed\n\n> **Warning:**") {
		t.Errorf("want the corruption warning under catalog b:\n%s", doc)
	}
	if suite := o.Evaluation_Suites[1]; suite.Result != gemara.Passed ||
		suite.EvaluationLog.Evaluations[0].AssessmentLogs[0].Result != gemara.Passed {
		t.Errorf("rendering changed the underlying assessment result: %+v", suite)
	}
}

func TestMarshalMarkdown_EscapesEverywhere(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"cat|<x>": {
		{"C|01", "R|1", gemara.Failed, "bad | worse\n<img src=x>"},
		{"C|01", "R|2", gemara.Passed, "a | b"},
	}}, "cat|<x>")
	o.ServiceName = "svc\n# not a heading"
	o.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[0].Recommendation = "use `x` | y"
	doc := string(o.marshalMarkdown())
	if strings.Contains(doc, "<img") || strings.Contains(doc, "<x>") {
		t.Errorf("raw HTML reached the document:\n%s", doc)
	}
	if !strings.HasPrefix(doc, "# Results for svc # not a heading\n") {
		t.Errorf("a line break in the service name started a new line:\n%s", doc)
	}
	tables := mdTables(t, doc)
	row := tables[1][2]
	if mdUnescape(row[3]) != "bad | worse\n<img src=x>" || mdUnescape(row[4]) != "use `x` | y" || mdUnescape(row[2]) != "R|1" {
		t.Errorf("cells do not read back: %q", row)
	}
	if mdUnescape(tables[0][2][0]) != "cat|<x>" {
		t.Errorf("catalog cell = %q", tables[0][2][0])
	}
}

// The document must agree with the run's exit code: a catalog lists
// requirements that need attention exactly when ExitCodeFor reports TestFail.
// Each result runs through Mobilize, so the results are the SDK's own.
func TestMarshalMarkdown_AgreesWithExitCode(t *testing.T) {
	for _, result := range mdResults {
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
			doc := string(o.marshalMarkdown())
			listed := strings.Contains(doc, "### Needs attention")
			failed := ExitCodeFor(o, err) == shared.TestFail
			if listed != failed {
				t.Errorf("needs attention listed = %v, but ExitCodeFor fails = %v:\n%s", listed, failed, doc)
			}
			if !strings.Contains(doc, "- Result: **"+o.Evaluation_Suites[0].Result.String()+"**") {
				t.Errorf("overall result is not the suite's %v:\n%s", o.Evaluation_Suites[0].Result, doc)
			}
			var row []string
			for _, table := range mdTables(t, doc)[1:] {
				for _, r := range table[2:] {
					if strings.HasPrefix(r[2], "CCC.Core.C01.TR01") {
						row = r
					}
				}
			}
			if row == nil || row[0] != result.String() || row[3] != markdownCell("step says "+result.String()) {
				t.Errorf("the requirement row is %q:\n%s", row, doc)
			}
			// What needs attention quotes the requirement; the rest do not.
			quoted := strings.Contains(row[2], "<br>When a port is exposed for non-SSH")
			if quoted != failed {
				t.Errorf("requirement text quoted = %v, needs attention = %v: %q", quoted, failed, row[2])
			}
		})
	}
}

// A catalog whose Evaluate fails has no requirement results, but it fails the
// run, so the summary must not say that nothing failed.
func TestMarshalMarkdown_SuiteThatCannotRun(t *testing.T) {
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
	doc := string(o.marshalMarkdown())
	if !strings.Contains(doc, "\n## cat: Unknown\n\n**This catalog did not finish evaluating.** See the plugin's log for the cause.\n") ||
		strings.Contains(doc, "No requirement failed") {
		t.Errorf("a catalog that could not run:\n%s", doc)
	}
}

// Only a catalog that fails the run with no failing requirement of its own is
// reported as not finished.
func TestMarshalMarkdown_UnfinishedCatalog(t *testing.T) {
	for _, tc := range []struct {
		suite, requirement gemara.Result
		want               string
	}{
		{gemara.Unknown, gemara.Passed, "did not finish"},
		{gemara.Unknown, gemara.Unknown, "Needs attention (1)"},
		{gemara.Failed, gemara.Failed, "Needs attention (1)"},
		{gemara.Passed, gemara.Passed, "No requirement failed"},
		{gemara.NotApplicable, gemara.NotApplicable, "No requirement failed"},
	} {
		o := mdFixture(map[string][]mdReq{"cat": {{"C01", "R1", tc.requirement, ""}}}, "cat")
		o.Evaluation_Suites[0].Result = tc.suite
		doc := string(o.marshalMarkdown())
		for _, text := range []string{"did not finish", "Needs attention (1)", "No requirement failed"} {
			if strings.Contains(doc, text) != (text == tc.want) {
				t.Errorf("catalog %v with a %v requirement: want only %q:\n%s", tc.suite, tc.requirement, tc.want, doc)
			}
		}
	}
}

// A summary over the limit keeps the worst results of every catalog, leaves
// out the rest and says how many.
func TestMarshalMarkdown_Limit(t *testing.T) {
	if markdownLimit >= 1<<20 {
		t.Errorf("markdownLimit = %d, want less than GitHub's 1 MiB", markdownLimit)
	}
	reqs := func(prefix string) []mdReq {
		var reqs []mdReq
		for i := range 40 {
			for _, r := range mdResults {
				// Rows of one length, so none fits where a worse one did not.
				// The rows of problems have one more cell, which is empty.
				id := fmt.Sprintf("%s-%s-%02d", prefix, strings.ReplaceAll(r.String(), " ", ""), i)
				pad := 82 - len(id) - len(r.String())
				if markdownProblem(r) {
					pad -= len(" |")
				}
				reqs = append(reqs, mdReq{"C01", id, r, strings.Repeat("m", pad)})
			}
		}
		return reqs
	}
	o := mdFixture(map[string][]mdReq{"a": reqs("a"), "b": reqs("b")}, "a", "b")
	full := string(o.marshalMarkdown())
	if strings.Contains(full, "**Note:**") || strings.Count(full, "| C01 |") != 480 {
		t.Fatalf("a summary within the limit leaves rows out:\n%s", full)
	}
	if got := string(o.marshalMarkdownWithin(len(full))); got != full {
		t.Error("a summary of exactly the limit is cut")
	}

	note := regexp.MustCompile(`\n> \*\*Note:\*\* requirements left out .*: (\d+), of which (\d+) need attention\. [^\n]+\n$`)
	for limit := len(full) - 1; limit > 2000; limit -= 997 {
		doc := string(o.marshalMarkdownWithin(limit))
		if len(doc) > limit {
			t.Fatalf("limit %d gave %d bytes", limit, len(doc))
		}
		kept := map[string]int{}
		for _, table := range mdTables(t, doc)[1:] {
			for _, row := range table[2:] {
				kept[row[0]]++
			}
		}
		// A result is only shown when every worse one is, in both catalogs.
		total, cut := 0, false
		for _, r := range markdownResults {
			if n := kept[r.String()]; cut && n > 0 {
				t.Errorf("limit %d: %d %v rows are kept while worse ones are left out", limit, n, r)
			}
			cut = cut || kept[r.String()] < 80
			total += kept[r.String()]
		}
		m := note.FindStringSubmatch(doc)
		problems := kept["Failed"] + kept["Unknown"] + kept["Needs Review"]
		if m == nil || m[1] != strconv.Itoa(480-total) || m[2] != strconv.Itoa(240-problems) {
			t.Fatalf("limit %d: %d rows, %d of them problems, are kept, but the note says %q", limit, total, problems, m)
		}
		if !strings.Contains(doc, "| a | Failed | 240 | 40 | 40 | 40 | 40 | 40 | 40 |") || strings.Count(doc, "### Needs attention (120)") != 2 ||
			strings.Count(doc, "<details>") != strings.Count(doc, "</details>") {
			t.Fatalf("limit %d: the summary table, a heading or a closing tag is missing:\n%s", limit, doc)
		}
	}
}

// One requirement too long for the summary does not push out the others.
func TestMarshalMarkdown_LimitSkipsOneLongRow(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"cat": {
		{"C01", "R1", gemara.Failed, strings.Repeat("x", markdownLimit)},
		{"C01", "R2", gemara.Failed, "short"},
		{"C01", "R3", gemara.Passed, "fine"},
	}}, "cat")
	doc := string(o.marshalMarkdown())
	if len(doc) > markdownLimit || strings.Contains(doc, "| R1 |") || !strings.Contains(doc, "| R2 |") || !strings.Contains(doc, "| R3 |") ||
		!strings.Contains(doc, "limit: 1, of which 1 need attention") {
		t.Errorf("document of %d bytes:\n%.2000s", len(doc), doc)
	}
}

// The requirements listed under needs attention are the ones gemara's SARIF
// converter reports as other than passing. Both are written through
// WriteResults from the same results.
func TestWriteResults_MarkdownAgreesWithSARIF(t *testing.T) {
	var reqs []mdReq
	for _, r := range mdResults {
		reqs = append(reqs, mdReq{"C01", "TR-" + strings.ReplaceAll(r.String(), " ", ""), r, "message"})
	}
	write := func(output string) []byte {
		cfg := setBasicConfig()
		cfg.Output = output
		cfg.Write = true
		cfg.WriteDirectory = t.TempDir()
		o := mdFixture(map[string][]mdReq{"cat": reqs}, "cat")
		o.ServiceName = "svc"
		o.config = cfg
		for _, suite := range o.Evaluation_Suites {
			suite.config = cfg
		}
		if err := o.WriteResults(); err != nil {
			t.Fatalf("WriteResults(%s): %v", output, err)
		}
		ext := map[string]string{"markdown": "md", "sarif": "sarif"}[output]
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
	var sarifProblems []string
	for _, r := range sarif.Runs[0].Results {
		if r.Kind != "pass" {
			sarifProblems = append(sarifProblems, r.RuleID)
		}
	}
	tables := mdTables(t, string(write("markdown")))
	var mdProblems []string
	for _, row := range tables[1][2:] {
		mdProblems = append(mdProblems, row[2])
	}
	slices.Sort(sarifProblems)
	slices.Sort(mdProblems)
	if !slices.Equal(sarifProblems, mdProblems) || len(mdProblems) != 3 {
		t.Errorf("needs attention lists %v, SARIF reports %v as other than passing", mdProblems, sarifProblems)
	}
}

// TestMarshalMarkdown_Document pins the whole document for a small run, so a
// change to the layout shows up in review.
func TestMarshalMarkdown_Document(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"cat": {
		{"C01", "C01.TR01", gemara.Passed, "ok"},
		{"C01", "C01.TR02", gemara.Failed, "bad"},
		{"C02", "C02.TR01", gemara.NotApplicable, ""},
	}}, "cat")
	o.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[1].Recommendation = "Fix it."
	want := `# Results for my-service

- Plugin: my-plugin 1.2.3
- Result: **Failed**

| Catalog | Result | Requirements | Failed | Unknown | Needs Review | Passed | Not Applicable | Not Run |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| cat | Failed | 3 | 1 | 0 | 0 | 1 | 1 | 0 |

## cat: Failed

### Needs attention (1)

| Result | Control | Requirement | Message | Recommendation |
| --- | --- | --- | --- | --- |
| Failed | C01 | C01.TR02 | bad | Fix it. |

<details>
<summary>Other requirements (2)</summary>

| Result | Control | Requirement | Message |
| --- | --- | --- | --- |
| Passed | C01 | C01.TR01 | ok |
| Not Applicable | C02 | C02.TR01 | |

</details>
`
	if got := string(o.marshalMarkdown()); got != want {
		t.Errorf("document:\n%s\nwant:\n%s", got, want)
	}
}

func TestWriteResults_Markdown(t *testing.T) {
	path := writeResultsFixture(t, "markdown", false, nil)
	if filepath.Ext(path) != ".md" {
		t.Fatalf("results path = %s, want a .md file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("expected markdown output at %s: %v", path, err)
	}
	doc := string(data)
	if !strings.HasPrefix(doc, "# Results for test-service\n") || !strings.Contains(doc, "| test-catalog |") {
		t.Errorf("unexpected document:\n%s", doc)
	}
}

func TestWriteResults_UnsupportedOutputNamesMarkdown(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Output = "csv"
	cfg.Write = true
	cfg.WriteDirectory = t.TempDir()
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg}
	err := o.WriteResults()
	if err == nil || !strings.Contains(err.Error(), "'gemara', 'junit', and 'markdown'") {
		t.Errorf("err = %v, want it to list markdown", err)
	}
}

func TestSplitRow(t *testing.T) {
	for line, want := range map[string][]string{
		"| a | b |":         {"a", "b"},
		`| a \| b | c |`:    {`a \| b`, "c"},
		`| a \\| b |`:       {`a \\`, "b"},
		"| |":               {""},
		"not a row":         nil,
		`| ends escaped \|`: nil,
	} {
		if got := splitRow(line); !slices.Equal(got, want) {
			t.Errorf("splitRow(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestMarshalMarkdown_RunDetails(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"a": {{"C01", "R1", gemara.Passed, ""}}, "b": {{"C01", "R1", gemara.Passed, ""}}}, "a", "b")
	o.config = setBasicConfig()
	o.config.Policy.Applicability = []string{"maturity-1", "tlp_green"}
	o.Evaluation_Suites[1].EvaluationLog.Metadata.Date = "2026-01-02T03:04:05Z"
	doc := string(o.marshalMarkdown())
	if !strings.Contains(doc, "- Result: **Passed**\n- Applicability: maturity-1, tlp\\_green\n- Date: 2026-01-02T03:04:05Z\n") {
		t.Errorf("run details:\n%s", doc)
	}

	o.config.Policy.Applicability = nil
	o.Evaluation_Suites[1].EvaluationLog.Metadata.Date = ""
	doc = string(o.marshalMarkdown())
	if strings.Contains(doc, "- Applicability:") || strings.Contains(doc, "- Date:") {
		t.Errorf("empty details are printed:\n%s", doc)
	}
	o.config = nil
	if doc := string(o.marshalMarkdown()); strings.Contains(doc, "- Applicability:") {
		t.Errorf("a run without config prints applicability:\n%s", doc)
	}
}

func TestMarkdownDate_FirstSuiteWithOne(t *testing.T) {
	suites := []*EvaluationSuite{{}, {}, {}}
	if got := markdownDate(suites); got != "" {
		t.Errorf("no dates gave %q", got)
	}
	suites[1].EvaluationLog.Metadata.Date = "first"
	suites[2].EvaluationLog.Metadata.Date = "second"
	if got := markdownDate(suites); got != "first" {
		t.Errorf("markdownDate = %q, want the first suite with a date", got)
	}
}

func TestMarshalMarkdown_RequirementText(t *testing.T) {
	o := mdFixture(map[string][]mdReq{"cat": {
		{"C01", "C01.TR01", gemara.Failed, "bad"},
		{"C01", "C01.TR02", gemara.Passed, "ok"},
		{"C09", "C09.TR01", gemara.Unknown, "?"},
	}}, "cat")
	o.Evaluation_Suites[0].catalog = &gemara.ControlCatalog{Controls: []gemara.Control{
		{Id: "C01", AssessmentRequirements: []gemara.AssessmentRequirement{
			{Id: "C01.TR01", Text: "Traffic MUST use TLS | 1.2+."},
			{Id: "C01.TR02", Text: "Logs MUST be kept."},
		}},
		{Id: "C02"},
	}}
	tables := mdTables(t, string(o.marshalMarkdown()))
	attention, others := tables[1], tables[2]
	if attention[2][2] != `C01.TR01<br>Traffic MUST use TLS \| 1.2+.` {
		t.Errorf("C01.TR01 cell = %q", attention[2][2])
	}
	if attention[3][2] != "C09.TR01" {
		t.Errorf("a requirement missing from the catalog = %q, want its id alone", attention[3][2])
	}
	if others[2][2] != "C01.TR02" {
		t.Errorf("other requirements quote their text: %q", others[2][2])
	}
	if got := requirementTexts(nil); len(got) != 0 {
		t.Errorf("a nil catalog gave %v", got)
	}

	t.Run("controls that share a requirement id keep their own text", func(t *testing.T) {
		o := mdFixture(map[string][]mdReq{"cat": {{"C01", "TR01", gemara.Failed, ""}, {"C02", "TR01", gemara.Failed, ""}}}, "cat")
		o.Evaluation_Suites[0].catalog = &gemara.ControlCatalog{Controls: []gemara.Control{
			{Id: "C01", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "TR01", Text: "first"}}},
			{Id: "C02", AssessmentRequirements: []gemara.AssessmentRequirement{{Id: "TR01", Text: "second"}}},
		}}
		rows := mdTables(t, string(o.marshalMarkdown()))[1]
		if rows[2][2] != "TR01<br>first" || rows[3][2] != "TR01<br>second" {
			t.Errorf("requirement cells = %q and %q", rows[2][2], rows[3][2])
		}
	})
}

// The summary's counts are the SDK's own results: a run through Mobilize is
// written as json and as markdown, and the counts per catalog and result in
// the markdown summary match the assessment logs in the json.
func TestWriteResults_MarkdownCountsMatchJSON(t *testing.T) {
	results := map[string]gemara.Result{"cat-a": gemara.Failed, "cat-b": gemara.Passed, "cat-c": gemara.NeedsReview}
	write := func(output string) []byte {
		cfg := setBasicConfig()
		cfg.Output = output
		cfg.Write = true
		cfg.WriteDirectory = t.TempDir()
		cfg.Policy.ControlCatalogs = []string{"cat-a", "cat-b", "cat-c"}
		o := &EvaluationOrchestrator{PluginName: "test-plugin", config: cfg}
		for _, id := range cfg.Policy.ControlCatalogs {
			result := results[id]
			step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) { return result, "step", gemara.High }
			cat := getTestCatalogWithID(id)
			o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat, config: cfg,
				steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step}}})
		}
		if err := o.Mobilize(); err != nil {
			t.Fatalf("Mobilize: %v", err)
		}
		if err := o.WriteResults(); err != nil {
			t.Fatalf("WriteResults(%s): %v", output, err)
		}
		// Mobilize names the service from the config.
		ext := map[string]string{"markdown": "md", "json": "json"}[output]
		data, err := os.ReadFile(filepath.Join(cfg.WriteDirectory, o.ServiceName, o.ServiceName+"."+ext))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	var run struct {
		Suites []struct {
			CatalogID string `json:"catalog-id"`
			Result    string `json:"result"`
			Log       struct {
				Evaluations []struct {
					Logs []struct {
						Result string `json:"result"`
					} `json:"assessment-logs"`
				} `json:"evaluations"`
			} `json:"control-evaluations"`
		} `json:"evaluation-suites"`
	}
	if err := json.Unmarshal(write("json"), &run); err != nil {
		t.Fatal(err)
	}
	summary := mdTables(t, string(write("markdown")))[0]
	header := summary[0]
	if len(summary)-2 != len(run.Suites) {
		t.Fatalf("summary has %d catalogs, json %d", len(summary)-2, len(run.Suites))
	}
	for i, s := range run.Suites {
		row := summary[i+2]
		if row[0] != s.CatalogID || row[1] != s.Result {
			t.Errorf("summary row %q, json suite %s %s", row, s.CatalogID, s.Result)
		}
		counts := map[string]int{}
		total := 0
		for _, e := range s.Log.Evaluations {
			for _, l := range e.Logs {
				counts[l.Result]++
				total++
			}
		}
		if row[2] != strconv.Itoa(total) {
			t.Errorf("%s requirements = %s, json has %d", s.CatalogID, row[2], total)
		}
		for col := 3; col < len(header); col++ {
			if row[col] != strconv.Itoa(counts[header[col]]) {
				t.Errorf("%s %s = %s, json has %d", s.CatalogID, header[col], row[col], counts[header[col]])
			}
		}
	}
}
