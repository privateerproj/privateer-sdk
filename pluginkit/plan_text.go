package pluginkit

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// planStatusLabels are how the text output names each status.
var planStatusLabels = map[string]string{
	PlanRuns:          "runs",
	PlanNotApplicable: "not applicable",
	PlanNoSteps:       "no steps",
	PlanInvalid:       "invalid",
}

// WritePlanText writes the plan for people to read: a header naming the
// target, plugin and applicability, then each catalog with its counts and
// its requirements grouped by status, then the requested catalogs the run
// would skip, and last why the run would stop, if it would.
func WritePlanText(w io.Writer, p Plan) error {
	// Writes to the tabwriter are buffered; Flush returns any write error.
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	plugin := p.Plugin
	if p.PluginVersion != "" {
		plugin += " " + p.PluginVersion
	}
	_, _ = fmt.Fprintf(tw, "Plan for %s with %s\n", orDash(p.Target), orDash(plugin))
	_, _ = fmt.Fprintf(tw, "Applicability: %s", listOrNone(p.Applicability))
	if len(p.UnusedApplicability) > 0 {
		_, _ = fmt.Fprintf(tw, " (no requirement uses %s)", strings.Join(p.UnusedApplicability, ", "))
	}
	_, _ = fmt.Fprintln(tw)
	_, _ = fmt.Fprintf(tw, "Requested catalogs: %s\n", listOrNone(p.Requested))

	for _, c := range p.Catalogs {
		_, _ = fmt.Fprintf(tw, "\n%s", c.Catalog)
		if c.Requested != "" && c.Requested != c.Catalog {
			_, _ = fmt.Fprintf(tw, " (requested as %s)", c.Requested)
		}
		if c.Error != "" {
			_, _ = fmt.Fprintf(tw, ": not evaluated: %s\n", singleLine(c.Error))
			continue
		}
		counts := make([]string, 0, len(PlanStatuses))
		for _, status := range PlanStatuses {
			counts = append(counts, fmt.Sprintf("%d %s", c.Count(status), planStatusLabels[status]))
		}
		_, _ = fmt.Fprintf(tw, ": %s\n", strings.Join(counts, ", "))
		for _, status := range PlanStatuses {
			for _, r := range c.Requirements {
				if r.Status != status {
					continue
				}
				detail := r.Reason
				if status == PlanRuns {
					detail = strings.Join(r.Steps, ", ")
				}
				_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", planStatusLabels[status], orDash(r.Control), orDash(r.Requirement), singleLine(detail))
			}
		}
	}

	if len(p.Skipped) > 0 {
		_, _ = fmt.Fprint(tw, "\nSkipped catalogs:\n")
		for _, s := range p.Skipped {
			detail := s.Reason
			switch {
			case s.Reason == catalogNotFound:
				detail += " (available: " + listOrNone(p.Available) + ")"
			case len(s.Matches) > 0:
				detail += " (" + strings.Join(s.Matches, ", ") + ")"
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\n", s.Requested, detail)
		}
	}
	if p.Error != "" {
		_, _ = fmt.Fprintf(tw, "\nThe run would stop before evaluating anything: %s\n", singleLine(p.Error))
	}
	return tw.Flush()
}

// orDash stands in for an empty value in the text output.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// WritePlanJSON writes the plan as indented JSON, for scripts and for a
// harness to read back. HTML characters are left as they are, since the
// output is not for a browser.
func WritePlanJSON(w io.Writer, p Plan) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(p)
}
