package pluginkit

import (
	"slices"
	"sort"

	"github.com/gemaraproj/go-gemara"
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

// declaredGroups returns the applicability groups declared by the suite's
// registered catalog and by every catalog it imports controls from, so a title
// resolves for imported requirements too.
func declaredGroups(suite *EvaluationSuite) []gemara.Group {
	var groups []gemara.Group
	if suite.source != nil {
		groups = append(groups, suite.source.Metadata.ApplicabilityGroups...)
	}
	keys := make([]string, 0, len(suite.importedCatalogs))
	for key := range suite.importedCatalogs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if imported := suite.importedCatalogs[key].catalog; imported != nil {
			groups = append(groups, imported.Metadata.ApplicabilityGroups...)
		}
	}
	return groups
}

// resolveApplicability maps each configured value to the values the suite's
// requirements are matched against. Configs often name a group by its title,
// such as "Maturity Level 1" for the group with id "maturity-1", so:
//
//   - a value a requirement lists, or a declared group id, is kept as is;
//   - otherwise a value equal to a declared group's title becomes that group's
//     id, or every such id when titles repeat;
//   - anything else is kept as is, so errors name the value as configured.
//
// The result keeps the configured order without duplicates, and is never nil.
func resolveApplicability(suite *EvaluationSuite, configured []string, used map[string]bool) []string {
	ids := map[string]bool{}
	titles := map[string][]string{}
	for _, group := range declaredGroups(suite) {
		ids[group.Id] = true
		if group.Title != "" && !slices.Contains(titles[group.Title], group.Id) {
			titles[group.Title] = append(titles[group.Title], group.Id)
		}
	}
	resolved := make([]string, 0, len(configured))
	add := func(value string) {
		if !slices.Contains(resolved, value) {
			resolved = append(resolved, value)
		}
	}
	for _, value := range configured {
		if used[value] || ids[value] {
			add(value)
			continue
		}
		if groupIds, ok := titles[value]; ok {
			for _, id := range groupIds {
				add(id)
			}
			continue
		}
		add(value)
	}
	return resolved
}

// policyApplicability is the applicability the suite's requirements are
// matched against: the configured values with group titles resolved, once
// checkApplicability has run, and the configured values before that.
func (e *EvaluationSuite) policyApplicability() []string {
	if e.applicability != nil {
		return e.applicability
	}
	return e.config.Policy.Applicability
}

// checkApplicability resolves the configured applicability for each planned
// suite (see resolveApplicability) and stores it on the suite, so the check
// and requirement matching use the same values. It fails when the resolved
// values match no requirement of a planned suite: every requirement of that
// suite would be Not Applicable, no step would run for it, and it would report
// a pass.
//
// Only the suites Mobilize planned from policy.catalogs count, after imports
// resolve. A suite whose requirements list no value is skipped; those
// requirements are already reported invalid. A configured value that matches
// no requested requirement, even after title resolution, is logged, not
// rejected, because a top-level policy may be shared by services whose
// catalogs use different values.
func (v *EvaluationOrchestrator) checkApplicability(planned []*EvaluationSuite) error {
	configured := v.config.Policy.Applicability
	matched := map[string]bool{} // configured values that matched a requirement somewhere
	checked := false
	for _, suite := range planned {
		used := usedApplicability(suite)
		suite.applicability = resolveApplicability(suite, configured, used)
		if len(used) == 0 {
			continue
		}
		checked = true
		for _, value := range configured {
			if slices.ContainsFunc(resolveApplicability(suite, []string{value}, used), func(id string) bool { return used[id] }) {
				matched[value] = true
			}
		}
		if slices.ContainsFunc(suite.applicability, func(value string) bool { return used[value] }) {
			continue
		}
		inUse := make([]string, 0, len(used))
		for value := range used {
			inUse = append(inUse, value)
		}
		sort.Strings(inUse)
		return UNKNOWN_APPLICABILITY(suite.CatalogId, configured, inUse, "mob22")
	}
	if !checked || v.config.Logger == nil {
		return nil
	}
	var unused []string
	for _, value := range configured {
		if !matched[value] && !slices.Contains(unused, value) {
			unused = append(unused, value)
		}
	}
	if len(unused) > 0 {
		v.config.Logger.Warn("applicability values match no requirement in the requested catalogs", "unused", unused)
	}
	return nil
}
