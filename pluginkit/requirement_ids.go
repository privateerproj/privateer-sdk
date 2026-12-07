package pluginkit

import (
	"fmt"

	"github.com/gemaraproj/go-gemara"
)

// checkRequirementIds fails when two controls of one catalog list an assessment
// requirement with the same id. Steps are looked up by requirement id alone, so
// the steps written for one of them would also run, and report a result, for
// the other. Gemara requires unique control ids but not unique requirement ids.
//
// It runs on a catalog after its imports are merged in, because imported
// controls share the step lookup with the catalog's own controls. The same id
// in two different catalogs is not checked: each catalog is its own suite, and
// a catalog that imports controls repeats the ids of the catalog it imports from.
func checkRequirementIds(catalog *gemara.ControlCatalog) error {
	if catalog == nil {
		return nil
	}
	owner := make(map[string]string)
	for _, control := range catalog.Controls {
		for _, requirement := range control.AssessmentRequirements {
			first, seen := owner[requirement.Id]
			if !seen {
				owner[requirement.Id] = control.Id
				continue
			}
			if first != control.Id {
				return fmt.Errorf("requirement id %q is used by controls %q and %q", requirement.Id, first, control.Id)
			}
		}
	}
	return nil
}
