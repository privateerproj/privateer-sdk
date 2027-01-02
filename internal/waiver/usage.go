package waiver

import (
	"slices"

	"github.com/privateerproj/privateer-sdk/results"
)

// usage returns the live waivers that took no part in any finding, and those
// that did and are about to end.
func usage(report results.Report, waivers []Waiver, findings []Finding, opts Options) (unused, expiring []Waiver) {
	used := map[string]bool{}
	for _, finding := range findings {
		for _, id := range finding.Waivers {
			used[id] = true
		}
	}
	for _, w := range waivers {
		end, err := w.end()
		if err != nil || w.Expired(opts.Now) {
			continue
		}
		switch {
		case used[w.ID]:
			if end.Sub(opts.Now) <= opts.WarnWithin {
				expiring = append(expiring, w)
			}
		case checked(report, w):
			unused = append(unused, w)
		}
	}
	return unused, expiring
}

// checked reports whether the report holds what the waiver is about. A waiver
// for a target or catalog that was not run is not known to be unused.
func checked(report results.Report, w Waiver) bool {
	return slices.ContainsFunc(report.Targets, func(target results.Target) bool {
		return w.appliesToTarget(target.Target) && slices.ContainsFunc(target.Suites, func(suite results.Suite) bool {
			return w.Catalog == "" || w.Catalog == suite.Catalog
		})
	})
}
