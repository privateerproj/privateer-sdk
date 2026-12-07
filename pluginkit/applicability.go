package pluginkit

import (
	"sort"

	"github.com/gemaraproj/go-gemara"
)

// declaredApplicability returns the id of every applicability group declared
// by the catalogs of the registered suites. A suite whose catalog has not been
// loaded contributes nothing.
func (v *EvaluationOrchestrator) declaredApplicability() map[string]bool {
	declared := map[string]bool{}
	for _, suite := range v.possibleSuites {
		for _, catalog := range []*gemara.ControlCatalog{suite.source, suite.catalog} {
			if catalog == nil {
				continue
			}
			for _, group := range catalog.Metadata.ApplicabilityGroups {
				declared[group.Id] = true
			}
		}
	}
	return declared
}

// checkApplicability fails when the configured applicability names a value that
// no loaded catalog declares. Such a value matches no requirement, so every
// requirement would be Not Applicable, no step would run, and the run would
// exit TestPass.
//
// When no loaded catalog declares any applicability group there is nothing to
// check the values against, so the check is skipped. That covers catalogs
// registered by plugins that predate applicability groups.
func (v *EvaluationOrchestrator) checkApplicability() error {
	declared := v.declaredApplicability()
	if len(declared) == 0 {
		return nil
	}
	var unknown []string
	seen := map[string]bool{}
	for _, value := range v.config.Policy.Applicability {
		if !declared[value] && !seen[value] {
			seen[value] = true
			unknown = append(unknown, value)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	valid := make([]string, 0, len(declared))
	for id := range declared {
		valid = append(valid, id)
	}
	sort.Strings(valid)
	return UNKNOWN_APPLICABILITY(unknown, valid, "mob22")
}
