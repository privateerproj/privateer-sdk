package pluginkit

import (
	"slices"
	"sort"
)

// usedApplicability returns every applicability value listed by a requirement
// of the suite's resolved catalog, imported requirements included. Requirements
// are matched against these values, not the groups the catalog declares.
func usedApplicability(suite *EvaluationSuite) map[string]bool {
	used := map[string]bool{}
	if suite.catalog == nil {
		return used
	}
	for _, control := range suite.catalog.Controls {
		for _, requirement := range control.AssessmentRequirements {
			for _, value := range requirement.Applicability {
				used[value] = true
			}
		}
	}
	return used
}

// checkApplicability fails when the configured applicability matches no
// requirement of a planned suite. Every requirement of that suite would be
// Not Applicable, no step would run for it, and it would report a pass.
//
// Only the suites Mobilize planned from policy.catalogs count, after imports
// resolve. A
// suite whose requirements list no value is skipped; those requirements are
// already reported invalid. A configured value that no requested requirement
// uses is logged, not rejected, because a top-level policy may be shared by
// services whose catalogs use different values.
func (v *EvaluationOrchestrator) checkApplicability(planned []*EvaluationSuite) error {
	configured := v.config.Policy.Applicability
	usedAnywhere := map[string]bool{}
	for _, suite := range planned {
		used := usedApplicability(suite)
		if len(used) == 0 {
			continue
		}
		for value := range used {
			usedAnywhere[value] = true
		}
		if slices.ContainsFunc(configured, func(value string) bool { return used[value] }) {
			continue
		}
		inUse := make([]string, 0, len(used))
		for value := range used {
			inUse = append(inUse, value)
		}
		sort.Strings(inUse)
		return UNKNOWN_APPLICABILITY(suite.CatalogId, configured, inUse, "mob22")
	}
	if len(usedAnywhere) == 0 || v.config.Logger == nil {
		return nil
	}
	var unused []string
	for _, value := range configured {
		if !usedAnywhere[value] && !slices.Contains(unused, value) {
			unused = append(unused, value)
		}
	}
	if len(unused) > 0 {
		v.config.Logger.Warn("applicability values match no requirement in the requested catalogs", "unused", unused)
	}
	return nil
}
