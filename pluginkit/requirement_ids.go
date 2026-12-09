package pluginkit

import (
	"github.com/gemaraproj/go-gemara"
)

// requirementIdConflict is a requirement id listed by two controls of one
// catalog: First is the control that listed it first, Second a later one.
type requirementIdConflict struct {
	Id, First, Second string
}

// requirementIdConflicts returns every requirement id that two controls of one
// catalog list, once for each later control that repeats it. Steps are looked
// up by requirement id alone, so the steps written for one of those controls
// also run, and report a result, for the other. Gemara requires unique control
// ids but not unique requirement ids, so this is reported, not rejected.
//
// It runs on a catalog after its imports are merged in, because imported
// controls share the step lookup with the catalog's own controls. The same id
// in two different catalogs is not checked: each catalog is its own suite, and
// a catalog that imports controls repeats the ids of the catalog it imports from.
func requirementIdConflicts(catalog *gemara.ControlCatalog) []requirementIdConflict {
	if catalog == nil {
		return nil
	}
	var conflicts []requirementIdConflict
	owner := make(map[string]string)
	reported := make(map[[2]string]bool)
	for _, control := range catalog.Controls {
		for _, requirement := range control.AssessmentRequirements {
			first, seen := owner[requirement.Id]
			if !seen {
				owner[requirement.Id] = control.Id
				continue
			}
			key := [2]string{requirement.Id, control.Id}
			if first == control.Id || reported[key] {
				continue
			}
			reported[key] = true
			conflicts = append(conflicts, requirementIdConflict{Id: requirement.Id, First: first, Second: control.Id})
		}
	}
	return conflicts
}

// warnRequirementIdConflicts logs each requirement id that two controls of the
// suite's catalog share. The run continues.
func (v *EvaluationOrchestrator) warnRequirementIdConflicts(suite *EvaluationSuite) {
	for _, c := range requirementIdConflicts(suite.catalog) {
		v.config.Logger.Warn("requirement id is used by more than one control; steps mapped to it run and report for each of them",
			"catalog", suite.CatalogId, "requirement", c.Id, "controls", []string{c.First, c.Second})
	}
}
