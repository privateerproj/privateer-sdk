// Package waiver accepts known findings until a date.
//
// A team records, in a file kept with its project, which failing controls it
// accepts, why, and until when. Applying that file to a run's results
// separates the findings someone has accepted from the ones nobody has. A
// waiver never changes what a run writes: it is read beside the results.
package waiver

import (
	"errors"
	"fmt"
	"strings"
)

// AnyTarget makes a waiver apply to every target.
const AnyTarget = "*"

// Waiver accepts one failing control, or one of its assessment requirements.
type Waiver struct {
	// ID names the waiver, so it can be reported and removed.
	ID string `yaml:"id" json:"id"`
	// Target is a target name from the config, or AnyTarget.
	Target string `yaml:"target" json:"target"`
	// Catalog limits the waiver to one catalog. Empty covers the control in
	// whichever catalog it appears.
	Catalog string `yaml:"catalog,omitempty" json:"catalog,omitempty"`
	// Control is the ID of the control that is accepted.
	Control string `yaml:"control" json:"control"`
	// Requirement limits the waiver to one assessment requirement.
	Requirement string `yaml:"requirement,omitempty" json:"requirement,omitempty"`
	// Reason says why the finding is accepted.
	Reason string `yaml:"reason" json:"reason"`
	// Owner is who answers for it.
	Owner string `yaml:"owner,omitempty" json:"owner,omitempty"`
	// Created is the day the waiver was added, as YYYY-MM-DD.
	Created string `yaml:"created,omitempty" json:"created,omitempty"`
	// Expires is the last day the waiver applies, as YYYY-MM-DD in UTC.
	Expires string `yaml:"expires" json:"expires"`
}

// Validate reports every reason the waiver cannot be used.
func (w Waiver) Validate() error {
	var problems []error
	for _, field := range []struct{ name, value string }{
		{"id", w.ID}, {"target", w.Target}, {"control", w.Control}, {"reason", w.Reason}, {"expires", w.Expires},
	} {
		if strings.TrimSpace(field.value) == "" {
			problems = append(problems, fmt.Errorf("%s is required", field.name))
		}
	}
	if w.Expires != "" {
		if _, err := w.end(); err != nil {
			problems = append(problems, err)
		}
	}
	if w.Created != "" {
		if _, err := parseDate("created", w.Created); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// AppliesTo reports whether the waiver is about this control of this target,
// in this catalog. Target names match case-insensitively, as a run matches
// them.
func (w Waiver) AppliesTo(target, catalog, control string) bool {
	return w.appliesToTarget(target) && (w.Catalog == "" || w.Catalog == catalog) && w.Control == control
}

func (w Waiver) appliesToTarget(target string) bool {
	return w.Target == AnyTarget || strings.EqualFold(w.Target, target)
}

// sameScope reports whether two waivers accept exactly the same thing.
func (w Waiver) sameScope(other Waiver) bool {
	return strings.EqualFold(w.Target, other.Target) && w.Catalog == other.Catalog &&
		w.Control == other.Control && w.Requirement == other.Requirement
}
