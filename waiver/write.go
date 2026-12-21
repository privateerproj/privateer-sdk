package waiver

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// WriteText prints the outcome for a person: what fails the check first, then
// what was accepted, then a count.
func (o Outcome) WriteText(w io.Writer) error {
	var b strings.Builder
	for _, blocker := range o.Blockers {
		fmt.Fprintf(&b, "BLOCKED   %s  %s\n", Printable(blocker.Target), blocker.describe())
	}
	for _, state := range []State{Unwaived, Expired, Waived} {
		for _, f := range o.Findings {
			if f.State != state {
				continue
			}
			fmt.Fprintf(&b, "%-8s  %s  %s  %s", strings.ToUpper(string(state)), Printable(f.Target), Printable(f.Control), Printable(f.Result))
			if len(f.Waivers) > 0 {
				fmt.Fprintf(&b, "  [%s]", Printable(strings.Join(f.Waivers, ", ")))
			}
			b.WriteString("\n")
			if state == Waived {
				continue
			}
			if f.Message != "" {
				fmt.Fprintf(&b, "          %s\n", Printable(f.Message))
			}
			// Without a waiver in play, every failing requirement is uncovered,
			// which the finding already says.
			if len(f.Waivers) > 0 && len(f.Uncovered) > 0 {
				fmt.Fprintf(&b, "          not covered: %s\n", Printable(strings.Join(f.Uncovered, ", ")))
			}
		}
	}
	for _, waiver := range o.Expiring {
		fmt.Fprintf(&b, "Warning: waiver %s expires on %s\n", Printable(waiver.ID), Printable(waiver.Expires))
	}
	for _, waiver := range o.Unused {
		fmt.Fprintf(&b, "Note: waiver %s matched nothing; consider removing it\n", Printable(waiver.ID))
	}
	fmt.Fprintf(&b, "%d unwaived, %d expired, %d waived", o.Unwaived, o.Expired, o.Waived)
	if n := len(o.Blockers); n > 0 {
		fmt.Fprintf(&b, ", %d blocked", n)
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

func (b Blocker) describe() string {
	where := ""
	if b.Catalog != "" {
		where = " in " + Printable(b.Catalog)
	}
	switch b.Kind {
	case Corrupted:
		return "a change could not be undone" + where
	case SuiteFailed:
		return "the suite" + where + " failed: " + Printable(b.Detail)
	default:
		return "results not known: " + Printable(b.Detail)
	}
}

// Printable returns s as it is, or quoted when it holds anything that is not
// printable. Results and waiver files can carry text from a target, and a
// control character must not reach a terminal.
func Printable(s string) string {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}
