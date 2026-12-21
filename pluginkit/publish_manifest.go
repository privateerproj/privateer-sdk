package pluginkit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gemaraproj/go-gemara"
	"github.com/revanite-io/grc-store-protocol/slug"
)

// PublishManifestCommand is the plugin subcommand that emits the grc.store
// publish manifest as JSON. command.NewPluginCommands wires it onto every
// plugin, and `pvtr publish` execs it on the built binary to read the plugin's
// coordinate and evaluated catalogs — rather than taking them as flags a
// non-owner could forge. Shared here so the producer (publish) and the plugin
// command that emits it can't drift on the name.
const PublishManifestCommand = "publish-manifest"

// CatalogsOnlyFlag makes the publish-manifest subcommand emit only the catalogs
// declared with AddCatalogs, without the publish-only checks (Publisher,
// License). `pvtr install --local` uses it, since a plugin under development
// can be installed and run before it is ready to publish.
const CatalogsOnlyFlag = "catalogs-only"

// PublishManifest is the machine-readable descriptor `pvtr publish` reads from a
// built plugin (via the publish-manifest subcommand) in place of CLI flags. The
// plugin coordinate is Publisher + PluginName. Catalogs declared with
// AddCatalogs are emitted as coordinates plus the plugin's step keys, and pvtr
// publish fetches each catalog from grc.store to build the linkage. Catalogs
// embedded with AddReferenceCatalogs are emitted as a ready
// linkage under the catalog's OWN owner (metadata.author.id), so a plugin that
// evaluates someone else's catalog links to the real owner instead of falsely
// claiming it under the plugin's own namespace; CatalogNamespaces overrides
// that owner when author.id does not match the grc.store namespace.
type PublishManifest struct {
	// Coordinate is the plugin's grc.store coordinate "<publisher>/<plugin_id>".
	Coordinate string `json:"coordinate"`
	// License is the plugin's declared publication license, the raw SPDX
	// expression from orchestrator.License. It is carried verbatim here; pvtr
	// validates and canonicalizes it at publish time (grc-store-protocol/spdx is
	// not imported into the plugin binary).
	License string `json:"license"`
	// Catalogs are the grc.store coordinates declared with AddCatalogs, in
	// declaration order. pvtr publish fetches and verifies each one and
	// intersects its assessment-requirement ids with Steps.
	Catalogs []string `json:"catalogs,omitempty"`
	// Steps are the assessment-requirement ids the plugin registered steps for,
	// sorted and deduplicated across suites.
	Steps []string `json:"steps,omitempty"`
	// Evaluates is the control-catalog linkage for embedded catalogs,
	// deterministically ordered. Empty for a plugin that only declares Catalogs.
	Evaluates []EvaluatesDeclaration `json:"evaluates"`
}

// EvaluatesDeclaration is one control-catalog linkage in the publish manifest.
// The JSON shape matches the OCI config blob's evaluates entry so the publish
// command can map it across without translation noise.
type EvaluatesDeclaration struct {
	Catalog        string   `json:"catalog"`         // "<namespace>/<catalog_id>"
	CatalogVersion string   `json:"catalog_version"` //nolint:tagliatelle // wire contract
	RequirementIDs []string `json:"requirement_ids"` //nolint:tagliatelle // wire contract
}

// PublishManifest assembles the publish descriptor from the orchestrator's
// Publisher + PluginName and its embedded reference catalogs: the coordinate is
// <Publisher>/<PluginName>, and each evaluated catalog is namespaced under its
// own owner (metadata.author.id), with id/version/control-ids read from the
// catalog itself. It fails closed (no manifest) when Publisher or PluginName is
// unset, when no catalogs are loaded, when a catalog has no version or controls,
// when a catalog has no author id and no CatalogNamespaces override (we will
// not synthesize an owner — claiming an unattributed catalog under any namespace
// is a false claim), when the resolved namespace is not a grc.store slug, or
// when two catalogs resolve to the same namespace/slug coordinate. Every case is
// a "this plugin cannot be published yet" error
// the author fixes in code or catalog metadata. A plugin RUNS without these; it
// cannot be PUBLISHED without them.
func (v *EvaluationOrchestrator) PublishManifest() (PublishManifest, error) {
	publisher := strings.TrimSpace(v.Publisher)
	if publisher == "" {
		return PublishManifest{}, fmt.Errorf("plugin declares no grc.store Publisher (author/org id); set orchestrator.Publisher before it can be published")
	}
	pluginID := strings.TrimSpace(v.PluginName)
	if pluginID == "" {
		return PublishManifest{}, fmt.Errorf("plugin has no PluginName to use as its grc.store plugin id")
	}
	if strings.Contains(publisher, "/") || strings.Contains(pluginID, "/") {
		return PublishManifest{}, fmt.Errorf("publisher %q and pluginName %q must not contain '/': the coordinate is exactly <publisher>/<plugin_id>", publisher, pluginID)
	}
	license := strings.TrimSpace(v.License)
	if license == "" {
		return PublishManifest{}, fmt.Errorf("plugin declares no License (grc.store requires one on every publication); set orchestrator.License to an SPDX expression (e.g. \"Apache-2.0\") before it can be published")
	}
	if len(v.referenceCatalogs) == 0 && len(v.catalogCoordinates) == 0 {
		return PublishManifest{}, fmt.Errorf("plugin has no catalogs, so it evaluates nothing and cannot be published; declare them with AddCatalogs first")
	}

	catalogs := v.DeclaredCatalogs()
	steps := v.stepKeys()
	if len(catalogs) > 0 && len(steps) == 0 {
		return PublishManifest{}, fmt.Errorf("plugin declares catalogs but registers no evaluation steps; add a suite with AddEvaluationSuite first")
	}

	evals := make([]EvaluatesDeclaration, 0, len(v.referenceCatalogs))
	// resolved maps an emitted "<namespace>/<slug>" coordinate to the raw
	// catalog id that produced it. Two different raw ids can slugify to the same
	// segment (a_b and a-b, CCC.X and ccc.x) even though referenceCatalogs only
	// dedupes the exact id; publishing both would emit duplicate evaluates
	// entries and mix one catalog's requirement ids into the other.
	resolved := make(map[string]string, len(v.referenceCatalogs))
	for id, catalog := range v.referenceCatalogs {
		if v.declaredCatalog(id) != nil {
			continue // a declared coordinate is linked by pvtr publish, not here
		}
		version := strings.TrimSpace(catalog.Metadata.Version)
		if version == "" {
			return PublishManifest{}, fmt.Errorf("evaluated catalog %q has no metadata.version", id)
		}

		// requirement_ids is assessment-requirement ids, per the wire contract in
		// grc-store-protocol/pluginspec — the same id space evaluation steps are
		// keyed by. Read them from the catalog's OWN controls: addEvaluationSuite
		// no longer mutates the shared catalog (copy-on-import), so referenceCatalogs
		// entries carry only the catalog's own controls here. Deduplicated as cheap
		// hardening against any future source of duplicate ids.
		seen := map[string]bool{}
		reqs := make([]string, 0, len(catalog.Controls))
		for _, c := range catalog.Controls {
			for _, r := range c.AssessmentRequirements {
				if r.Id != "" && !seen[r.Id] {
					seen[r.Id] = true
					reqs = append(reqs, r.Id)
				}
			}
		}
		if len(reqs) == 0 {
			return PublishManifest{}, fmt.Errorf("evaluated catalog %q declares no assessment requirements", id)
		}
		slices.Sort(reqs)

		// Resolve the catalog's owning namespace for an ACCURATE cross-link. The
		// catalog itself is the source of truth via metadata.author.id; an explicit
		// CatalogNamespaces override wins for the rare case where author.id doesn't
		// match the namespace the catalog is published under on grc.store. We never
		// fall back to the plugin's own Publisher — claiming a catalog we don't own
		// under our namespace is a false attribution. Fail closed if neither yields
		// a namespace, rather than synthesizing one.
		ns := strings.TrimSpace(catalog.Metadata.Author.Id)
		if override, ok := v.CatalogNamespaces[id]; ok {
			override = strings.TrimSpace(override)
			if override == "" || strings.Contains(override, "/") || !slug.IsSlug(override) {
				return PublishManifest{}, fmt.Errorf("CatalogNamespaces[%q] = %q is not a valid namespace (want a grc.store slug: lowercase letters, digits, '.', '-')", id, override)
			}
			ns = override
		}
		if ns == "" {
			return PublishManifest{}, fmt.Errorf("evaluated catalog %q has no metadata.author.id and no CatalogNamespaces override; cannot determine its owning grc.store namespace (set the catalog's author id, or map it in CatalogNamespaces)", id)
		}
		// The hub serves namespaces in slug form, so an author id like "FINOS"
		// or "FINOS CCC" would publish a coordinate nothing can fetch. Fail
		// closed instead of slugifying it: that could silently land on someone
		// else's namespace.
		if !slug.IsSlug(ns) {
			return PublishManifest{}, fmt.Errorf("catalog %q owner namespace %q (from metadata.author.id) is not a grc.store slug; use lowercase letters, digits, '.', '-' (set the catalog's author id, or map it in CatalogNamespaces)", id, ns)
		}

		coord := ns + "/" + slug.Slugify(id)
		if other, ok := resolved[coord]; ok {
			return PublishManifest{}, fmt.Errorf("catalogs %q and %q both resolve to %q; the hub serves them as one catalog and would mix their requirement ids (rename one catalog id or map it in CatalogNamespaces)", other, id, coord)
		}
		resolved[coord] = id

		evals = append(evals, EvaluatesDeclaration{
			// grc.store serves a catalog under slug(metadata.id) (internal/verify
			// enforces it on fetch), so the raw id would name a catalog install
			// cannot find.
			Catalog:        coord,
			CatalogVersion: version,
			RequirementIDs: reqs,
		})
	}
	// Stable order: referenceCatalogs is a map, so sort the output so the manifest
	// (and the downstream signed config blob) is byte-deterministic.
	slices.SortFunc(evals, func(a, b EvaluatesDeclaration) int { return strings.Compare(a.Catalog, b.Catalog) })

	return PublishManifest{Coordinate: publisher + "/" + pluginID, License: license, Catalogs: catalogs, Steps: steps, Evaluates: evals}, nil
}

// DeclaredCatalogs returns the grc.store coordinates declared with AddCatalogs,
// in declaration order, or nil if there are none.
func (v *EvaluationOrchestrator) DeclaredCatalogs() []string {
	var catalogs []string
	for _, c := range v.catalogCoordinates {
		catalogs = append(catalogs, c.String())
	}
	return catalogs
}

// stepKeys returns the sorted, deduplicated assessment-requirement ids across
// every registered suite.
func (v *EvaluationOrchestrator) stepKeys() []string {
	seen := map[string]bool{}
	var keys []string
	add := func(steps map[string][]gemara.AssessmentStep) {
		for k := range steps {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	for _, s := range v.possibleSuites {
		add(s.steps)
	}
	slices.Sort(keys)
	return keys
}
