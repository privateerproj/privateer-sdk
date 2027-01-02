package pluginkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/gemaraproj/go-gemara/gemaraconv"
	"github.com/goccy/go-yaml"
	"github.com/privateerproj/privateer-sdk/ai"
	"github.com/privateerproj/privateer-sdk/ai/provider"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/utils"
)

// EvaluationOrchestrator gets the plugin in position to execute the specified evaluation suites.
type EvaluationOrchestrator struct {
	ServiceName   string `json:"service-name" yaml:"service-name"`
	PluginName    string `json:"plugin-name" yaml:"plugin-name"`
	PluginUri     string `json:"plugin-uri" yaml:"plugin-uri"`
	PluginVersion string `json:"plugin-version" yaml:"plugin-version"`
	// Publisher is the grc.store author/org id that owns this plugin (and, by
	// convention, the catalogs it evaluates). With PluginName it forms the publish
	// coordinate <Publisher>/<PluginName>, and it is the namespace of every
	// evaluated catalog in the publish manifest. Inert at run time; required only
	// to publish (a plugin runs without it, but cannot be published without it).
	Publisher string `json:"publisher,omitempty" yaml:"publisher,omitempty"`
	// License is the plugin's publication license as an SPDX expression
	// (e.g. "Apache-2.0", or "Apache-2.0 OR MIT"; use a LicenseRef-… token for a
	// custom license). grc.store requires it on every publication and it is
	// recorded in the signed plugin config. Like Publisher it is inert at run time
	// and required only to publish; pvtr validates and canonicalizes it (via
	// grc-store-protocol/spdx) at publish time, so the plugin only declares the
	// raw string here.
	License string `json:"license,omitempty" yaml:"license,omitempty"`
	// CatalogNamespaces optionally maps a reference-catalog id to the grc.store
	// namespace that owns it, for plugins that evaluate catalogs published by
	// someone else (e.g. a community plugin evaluating ossf/osps-baseline). A
	// catalog not listed here is namespaced by its own metadata.author.id;
	// publishing fails closed when it has neither, because filing someone
	// else's catalog under Publisher would be a false attribution. Only the
	// AddReferenceCatalogs path needs this; a coordinate declared with
	// AddCatalogs already carries its namespace.
	CatalogNamespaces map[string]string  `json:"catalog-namespaces,omitempty" yaml:"catalog-namespaces,omitempty"`
	Payload           any                `json:"payload,omitempty" yaml:"payload,omitempty"`
	Evaluation_Suites []*EvaluationSuite `json:"evaluation-suites" yaml:"evaluation-suites"` // EvaluationSuite is a map of evaluations to their catalog names

	// possibleSuites holds every registered suite. A suite registered against a
	// declared coordinate has no catalog until Mobilize loads it from the cache.
	possibleSuites    []*EvaluationSuite
	referenceCatalogs map[string]*gemara.ControlCatalog
	// catalogCoordinates are the grc.store catalogs declared with AddCatalogs, in
	// declaration order. They are read from the install cache at Mobilize (the
	// cache location comes from config) and keyed in referenceCatalogs by their
	// full coordinate, so two versions of one catalog coexist.
	catalogCoordinates []CatalogCoordinate
	requiredVars       []string
	config             *config.Config
	loader             DataLoader
	changeManager      *ChangeManager
	targetBuilder      TargetBuilder
	benchmark          *BenchmarkReport
	// suitePayloads holds what each suite loader returned in this run's
	// loadPayload, one entry per loader run, for the benchmark's API call count.
	suitePayloads []any
	// sarifConverter replaces SARIF conversion in tests. We can't force a
	// failure that reaches the conversion error branch in WriteResults except
	// by mocking the function, so tests replace it with a broken one. Nil uses
	// gemaraconv.
	sarifConverter func(gemara.EvaluationLog, *gemara.ControlCatalog) ([]byte, error)
}

// DataLoader is a function type for loading plugin data from configuration.
type DataLoader func(*config.Config) (any, error)

// TargetBuilder describes the resource a run evaluated, for the target field
// of the emitted gemara EvaluationLog. It receives the resolved config so it
// can derive real-world identity from service vars (e.g. "owner/repo" for a
// GitHub repository plugin). When no builder is registered the target falls
// back to the service name from the run configuration.
type TargetBuilder func(*config.Config) gemara.Resource

// AddLoader sets the default data loader function for the orchestrator.
//
// When registered, loadPayload invokes this loader once before mobilizing
// suites and stores the result in v.Payload. Evaluation suites that do not
// specify their own loader (by passing nil to AddEvaluationSuite) inherit
// this shared payload.
func (v *EvaluationOrchestrator) AddLoader(loader DataLoader) {
	v.loader = loader
}

// AddChangeManager registers the changes this plugin's steps may apply to the
// target. Mobilize attaches it to every suite it runs, and only when the run
// sets invasive: otherwise Apply refuses every change, even after the
// deprecated ChangeManager.Allow. Changes applied during a suite are reverted
// when the suite ends, and a failed revert marks the suite corrupted. Steps
// reach the change manager through the plugin's own reference.
func (v *EvaluationOrchestrator) AddChangeManager(cm *ChangeManager) {
	if cm != nil {
		cm.registered = true
	}
	v.changeManager = cm
}

// AddTargetBuilder sets the function that identifies the evaluated resource
// in each emitted EvaluationLog. Fields left empty by the builder are
// backfilled from the service name so the log always identifies its target.
func (v *EvaluationOrchestrator) AddTargetBuilder(builder TargetBuilder) {
	v.targetBuilder = builder
}

// AddRequiredVars sets the required configuration variables for the orchestrator.
func (v *EvaluationOrchestrator) AddRequiredVars(vars []string) {
	v.requiredVars = vars
}

// AddReferenceCatalogs loads reference catalogs from a file system the plugin
// carries itself (typically an embed.FS). For a catalog published on
// grc.store, prefer AddCatalogs: `pvtr install` then fetches and verifies it
// instead of trusting the embedded copy.
func (v *EvaluationOrchestrator) AddReferenceCatalogs(dataDir string, files fs.FS) error {
	if v.referenceCatalogs == nil {
		v.referenceCatalogs = make(map[string]*gemara.ControlCatalog)
	}
	if dataDir == "" {
		return errors.New("data directory name cannot be empty")
	}
	catalogs, err := getPluginCatalogs(dataDir, files)
	if err != nil {
		return err
	}
	for _, catalog := range catalogs {
		if catalog.Metadata.Id == "" {
			return errors.New("catalog id cannot be empty")
		}
		if _, exists := v.referenceCatalogs[catalog.Metadata.Id]; exists {
			return fmt.Errorf("duplicate catalog id found: %s", catalog.Metadata.Id)
		}
		v.referenceCatalogs[catalog.Metadata.Id] = catalog
	}
	return nil
}

// AddCatalogs declares the grc.store catalogs this plugin evaluates, as
// "<namespace>/<id>@<version>" coordinates (the version is required: a plugin
// pins what it was written against). Nothing is read here; `pvtr install`
// fetches and verifies each catalog into the install cache, and Mobilize loads
// it from there, so `pvtr run` stays offline. In policy.catalogs a user names
// a suite by the full coordinate, or by the bare "<namespace>/<id>" (or the
// catalog's own metadata id) when the plugin declares one version of it.
func (v *EvaluationOrchestrator) AddCatalogs(coordinates ...string) error {
	parsed := make([]CatalogCoordinate, 0, len(coordinates))
	for _, raw := range coordinates {
		c, err := ParseCatalogCoordinate(raw)
		if err != nil {
			return err
		}
		if c.Version == "" {
			return fmt.Errorf("catalog coordinate %q has no version; declare <namespace>/<id>@<version>", raw)
		}
		if v.declaredCatalog(c.String()) != nil || slices.Contains(parsed, c) {
			return fmt.Errorf("duplicate catalog coordinate: %s", c)
		}
		parsed = append(parsed, c)
	}
	// Append only once every coordinate has validated, so a bad one later in the
	// call cannot leave the earlier ones half-declared.
	v.catalogCoordinates = append(v.catalogCoordinates, parsed...)
	return nil
}

// declaredCatalog returns the declared coordinate whose canonical form is s.
func (v *EvaluationOrchestrator) declaredCatalog(s string) *CatalogCoordinate {
	for i := range v.catalogCoordinates {
		if v.catalogCoordinates[i].String() == s {
			return &v.catalogCoordinates[i]
		}
	}
	return nil
}

// loadDeclaredCatalogs reads every AddCatalogs coordinate from the install
// cache and attaches each catalog to the suites registered against it. It runs inside
// Mobilize because the cache location comes from config. A missing file is an
// error naming the fix (run `pvtr install`); nothing is fetched here.
func (v *EvaluationOrchestrator) loadDeclaredCatalogs() error {
	if len(v.catalogCoordinates) == 0 {
		return nil
	}
	if v.referenceCatalogs == nil {
		v.referenceCatalogs = make(map[string]*gemara.ControlCatalog)
	}
	binariesDir := config.GetBinariesPath()
	for _, c := range v.catalogCoordinates {
		key := c.String()
		if _, loaded := v.referenceCatalogs[key]; loaded {
			continue
		}
		path := CatalogCachePath(binariesDir, c)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return CATALOG_NOT_INSTALLED(key, "mob15")
		}
		if err != nil {
			return BAD_CATALOG(v.PluginName, fmt.Sprintf("reading %s: %s", path, err), "mob16")
		}
		catalog, err := ParseCatalog(data)
		if err != nil {
			return BAD_CATALOG(v.PluginName, fmt.Sprintf("parsing %s: %s", path, err), "mob17")
		}
		// The same checks AddEvaluationSuite runs on an embedded catalog. A cached
		// catalog is signed, not necessarily populated, and a suite with no
		// controls evaluates nothing while still reporting an outcome.
		if len(catalog.Controls) == 0 {
			return BAD_CATALOG(v.PluginName, fmt.Sprintf("no controls provided in %s", key), "mob18")
		}
		if catalog.Metadata.Id == "" {
			return BAD_CATALOG(v.PluginName, fmt.Sprintf("no id found in catalog metadata in %s", key), "mob19")
		}
		v.referenceCatalogs[key] = catalog
	}
	for _, suite := range v.possibleSuites {
		if suite.source == nil {
			suite.catalog = v.referenceCatalogs[suite.CatalogId]
			suite.source = suite.catalog
		}
	}
	return nil
}

// AddEvaluationSuite adds an evaluation suite for the given catalog ID.
//
// The loader parameter specifies a data loader for this suite. Pass nil to inherit
// the shared orchestrator payload configured via AddLoader. If a non-nil loader is
// provided, it overrides the orchestrator loader for this suite and runs once for
// this suite during mobilization, even if other suites or AddLoader use the same
// loader. To fetch data once for several catalogs, register the loader with
// AddLoader and pass nil here, or wrap the loader in a sync.Once.
//
// Steps registered this way are named by symbol lookup at report time, which
// only resolves while the step is a plain function value. Plugins that adapt
// their steps through a closure should register via AddEvaluationSuiteTyped so
// the SDK resolves each step's name before wrapping it.
func (v *EvaluationOrchestrator) AddEvaluationSuite(catalogId string, loader DataLoader, steps map[string][]gemara.AssessmentStep) error {
	if catalogId == "" {
		return BAD_CATALOG(v.PluginName, "suite catalog id cannot be empty", "aos10")
	}
	if catalog, ok := v.referenceCatalogs[catalogId]; ok {
		if len(catalog.Controls) == 0 {
			return BAD_CATALOG(v.PluginName, "no controls provided", "aos20")
		}
		if catalog.Metadata.Id == "" {
			return BAD_CATALOG(v.PluginName, "no id found in catalog metadata", "aos30")
		}
		v.addEvaluationSuite(catalogId, catalog, loader, steps)
		return nil
	}
	// A declared grc.store coordinate is not loaded until Mobilize; register the
	// suite without a catalog, and let loadDeclaredCatalogs validate the cached
	// catalog and attach it there.
	if c := v.declaredCatalog(catalogId); c != nil {
		v.addEvaluationSuite(c.String(), nil, loader, steps)
		return nil
	}
	return BAD_CATALOG(v.PluginName, fmt.Sprintf("no reference catalog found with id '%s'", catalogId), "aos40")
}

// AddEvaluationSuiteForAllCatalogs registers the provided steps for every
// catalog declared with AddCatalogs or loaded via AddReferenceCatalogs.
// This allows plugin developers to define their step implementations once and
// have them automatically applied to all catalog versions.
//
// Pass nil for loader to inherit the shared orchestrator payload configured via AddLoader.
// A non-nil loader overrides the orchestrator loader and runs once for each
// catalog's suite. To fetch data once for every catalog, use AddLoader and pass nil.
func (v *EvaluationOrchestrator) AddEvaluationSuiteForAllCatalogs(loader DataLoader, steps map[string][]gemara.AssessmentStep) error {
	ids := v.allCatalogIDs()
	if len(ids) == 0 {
		return BAD_CATALOG(v.PluginName, "no catalogs declared or loaded", "aac10")
	}
	for _, catalogId := range ids {
		if err := v.AddEvaluationSuite(catalogId, loader, steps); err != nil {
			return err
		}
	}
	return nil
}

// allCatalogIDs lists every suite key a plugin can register against: loaded
// reference catalog ids in no particular order (they come from a map), then
// declared coordinates in declaration order. Nothing observable depends on that
// order — Mobilize runs suites in policy.catalogs order — except the "available"
// list in the no-match warning and error.
func (v *EvaluationOrchestrator) allCatalogIDs() []string {
	ids := make([]string, 0, len(v.referenceCatalogs)+len(v.catalogCoordinates))
	for id := range v.referenceCatalogs {
		ids = append(ids, id)
	}
	for _, c := range v.catalogCoordinates {
		if _, loaded := v.referenceCatalogs[c.String()]; !loaded {
			ids = append(ids, c.String())
		}
	}
	return ids
}

// addEvaluationSuite registers a suite under suiteId: the catalog's metadata
// id for an embedded catalog, or the full coordinate for a declared one (two
// versions of the same catalog share a metadata id, so the id alone cannot
// key them). A declared suite registers with a nil catalog, which
// loadDeclaredCatalogs attaches at Mobilize.
func (v *EvaluationOrchestrator) addEvaluationSuite(suiteId string, catalog *gemara.ControlCatalog, loader DataLoader, steps map[string][]gemara.AssessmentStep) {
	for _, existing := range v.possibleSuites {
		if existing.CatalogId == suiteId {
			return
		}
	}

	// Imports are resolved in Mobilize (resolveImports), not here: a declared
	// catalog is not loaded until then, and an embedded catalog may import from
	// one.
	suite := EvaluationSuite{
		CatalogId: suiteId,
		catalog:   catalog,
		source:    catalog,
		steps:     steps,
		config:    v.config,
	}

	// Leave suite.loader nil when no override is given so loadPayload
	// reuses the orchestrator payload instead of re-running v.loader per suite.
	if loader != nil {
		suite.loader = loader
	}
	v.possibleSuites = append(v.possibleSuites, &suite)
}

// resolveImports rebuilds the suite's catalog from its registered source plus
// the controls it imports. Copy-on-import: the shared referenceCatalogs entry
// stays pristine, because PublishManifest reads it and the published
// requirement_ids must list only the catalog's OWN ids. Rebuilding from
// source keeps repeated Mobilize calls from stacking imports.
func (v *EvaluationOrchestrator) resolveImports(suite *EvaluationSuite) {
	if suite.source == nil {
		return
	}
	imported := getImportedControls(suite.source, v.referenceCatalogs)
	// Logged at error level: the default level is error, and a run that skips
	// imported controls otherwise looks complete to the user.
	if len(imported.dropped) > 0 {
		v.config.Logger.Error("catalog imports controls that will not be evaluated", "catalog", suite.CatalogId, "controls", imported.dropped, "unmatched_catalogs", imported.unmatched)
	}
	if len(imported.shadowed) > 0 {
		v.config.Logger.Warn("catalog imports control ids it also defines; its own controls are evaluated", "catalog", suite.CatalogId, "controls", imported.shadowed)
	}
	if len(imported.duplicates) > 0 {
		v.config.Logger.Warn("catalog imports the same control id more than once; the first copy is evaluated", "catalog", suite.CatalogId, "controls", imported.duplicates)
	}
	suite.catalog = suite.source
	suite.importedFrom, suite.importedCatalogs = imported.from, imported.catalogs
	if len(imported.controls) > 0 {
		combined := *suite.source
		combined.Controls = append(append([]gemara.Control{}, suite.source.Controls...), imported.controls...)
		suite.catalog = &combined
	}
}

// importedCatalog is a catalog a suite imports controls from, with the
// referenceCatalogs key it was found under. For a declared grc.store catalog
// that key is the coordinate, which carries the version when the catalog's
// metadata does not.
type importedCatalog struct {
	key     string
	catalog *gemara.ControlCatalog
}

// importedControls is what a catalog's imports resolve to.
type importedControls struct {
	controls   []gemara.Control           // imported controls, in import order
	from       map[string]string          // control id -> reference id of the catalog it came from
	catalogs   map[string]importedCatalog // reference id -> that catalog
	unmatched  []string                   // import reference ids that matched no loaded catalog
	dropped    []string                   // imported control ids that will not be evaluated
	shadowed   []string                   // imported ids the importing catalog also defines; its own control is kept
	duplicates []string                   // ids imported more than once; the first copy is kept
}

// getImportedControls resolves the controls a catalog imports, and records
// for each one the catalog it came from, in one pass so the two cannot
// disagree. An import names a catalog by its metadata id; embedded catalogs
// are keyed by that id, declared ones by their coordinate, so a declared
// catalog is found by scanning values. Two declared versions of the same
// catalog share a metadata id and cannot be told apart, so that import counts
// as unmatched rather than silently picking one. A control id appears in the
// evaluation at most once: the importing catalog's own control wins over an
// imported one, and the first import wins over later ones.
func getImportedControls(catalog *gemara.ControlCatalog, referenceCatalogs map[string]*gemara.ControlCatalog) (result importedControls) {
	if len(catalog.Imports) == 0 {
		return result
	}
	own := make(map[string]bool, len(catalog.Controls))
	for _, c := range catalog.Controls {
		own[c.Id] = true
	}
	result.from = make(map[string]string)
	result.catalogs = make(map[string]importedCatalog)
	for _, importEntry := range catalog.Imports {
		key, refCatalog := findReferenceCatalog(referenceCatalogs, importEntry.ReferenceId)
		if refCatalog == nil {
			result.unmatched = append(result.unmatched, importEntry.ReferenceId)
			for _, mapping := range importEntry.Entries {
				result.dropped = append(result.dropped, mapping.ReferenceId)
			}
			continue
		}
		for _, mapping := range importEntry.Entries {
			if !slices.ContainsFunc(refCatalog.Controls, func(c gemara.Control) bool { return c.Id == mapping.ReferenceId }) {
				result.dropped = append(result.dropped, mapping.ReferenceId)
				continue
			}
			for i := range refCatalog.Controls {
				c := refCatalog.Controls[i]
				if c.Id != mapping.ReferenceId {
					continue
				}
				switch {
				case own[c.Id]:
					result.shadowed = append(result.shadowed, c.Id)
				case result.from[c.Id] != "":
					result.duplicates = append(result.duplicates, c.Id)
				default:
					result.controls = append(result.controls, c)
					result.from[c.Id] = importEntry.ReferenceId
					result.catalogs[importEntry.ReferenceId] = importedCatalog{key: key, catalog: refCatalog}
				}
				break
			}
		}
	}
	return result
}

// findReferenceCatalog returns the catalog an import names, and the
// referenceCatalogs key it is stored under.
func findReferenceCatalog(referenceCatalogs map[string]*gemara.ControlCatalog, id string) (string, *gemara.ControlCatalog) {
	if c, ok := referenceCatalogs[id]; ok {
		return id, c
	}
	var (
		foundKey string
		found    *gemara.ControlCatalog
	)
	for key, c := range referenceCatalogs {
		if c.Metadata.Id != id {
			continue
		}
		if found != nil {
			return "", nil // ambiguous
		}
		foundKey, found = key, c
	}
	return foundKey, found
}

// preflightAI refuses a bad AI configuration before any evidence is collected:
// found inside a step, it would only read as "needs review", the same as AI that
// was never configured. It sends nothing.
//
// What it cannot refuse but the operator should know about is logged at error
// level, because that is the default log level and a warning would not show.
func (v *EvaluationOrchestrator) preflightAI() error {
	if err := ai.CheckConfig(*v.config); err != nil {
		return BAD_CONFIG(err, "mob11")
	}
	// CheckConfig has already returned any error this can.
	aiConfig, on, _ := provider.ConfigFromSDKConfig(*v.config)
	if on && aiConfig.APIKey == "" {
		v.config.Logger.Error("AI is on without ai_api_key, so requests to ai_base_url carry no credential")
	}
	if ignored := provider.IgnoredSettings(*v.config); len(ignored) > 0 {
		v.config.Logger.Error("AI is off because ai_provider is not set; these settings are ignored", "settings", ignored)
	}
	return nil
}

// Mobilize initializes the orchestrator and executes all evaluation suites.
func (v *EvaluationOrchestrator) Mobilize() error {
	v.Evaluation_Suites = nil
	v.setupConfig()
	if v.config.Error != nil {
		return BAD_CONFIG(v.config.Error, "mob10")
	}

	if err := v.preflightAI(); err != nil {
		return err
	}

	if len(v.config.Policy.ControlCatalogs) == 0 {
		return BAD_CONFIG(errors.New("no control catalogs configured"), "mob20")
	}

	if err := v.loadDeclaredCatalogs(); err != nil {
		return err
	}
	for _, suite := range v.possibleSuites {
		v.resolveImports(suite)
		v.warnRequirementIdConflicts(suite)
	}

	// Decide which suites run before loading any payload, so a loader that
	// belongs only to an unrequested suite never runs.
	// Report a run with nothing to evaluate before any loader can fail and
	// hide that as a runtime error.
	if len(v.possibleSuites) == 0 {
		return NO_EVALUATION_SUITES("mob50")
	}
	planned, availableCatalogIDs, err := v.planSuites()
	if err != nil {
		return err
	}
	if len(planned) == 0 {
		return NO_MATCHING_CATALOGS(v.config.Policy.ControlCatalogs, availableCatalogIDs, "mob60")
	}
	if err := v.checkApplicability(planned); err != nil {
		return err
	}

	// Init before loadPayload so retrieval is timed; nil when off.
	var benchmarkStart time.Time
	if v.config.Benchmark {
		benchmarkStart = time.Now()
		v.benchmark = &BenchmarkReport{
			Schema:        BenchmarkSchema,
			PluginName:    v.PluginName,
			PluginVersion: v.PluginVersion,
		}
	}

	// An interrupt stops the run after the control in progress: the suite
	// reverts its changes and no later suite starts. Watch from before the
	// payload loads, so an interrupt during a slow load starts no suite.
	watch := watchInterrupt(v.config.Logger)
	defer watch.stop()
	// An interrupt that came before the watch, while the plugin waited for
	// its run or set it up, means nothing runs and nothing loads.
	if watch.requested() {
		v.config.Logger.Error("interrupted before the run started: evaluating nothing")
		return evaluationInterrupted("mob65")
	}

	err = v.loadPayload(planned)
	if err != nil {
		return BAD_LOADER(v.PluginName, err, "mob30")
	}

	v.ServiceName = v.config.ServiceName

	if v.PluginName == "" || v.ServiceName == "" {
		return EVALUATION_ORCHESTRATOR_NAMES_NOT_SET(v.ServiceName, v.PluginName, "mob40")
	}

	if v.config.Benchmark && v.config.BenchmarkPayloadOnly {
		v.config.Logger.Trace("Payload-only benchmark: skipping assessment")
		return v.finalizeBenchmark(benchmarkStart)
	}

	v.config.Logger.Trace("Mobilization beginning")

	if v.changeManager != nil {
		v.changeManager.logger = v.config.Logger
		if v.changeManager.Allowed && !v.config.Invasive {
			v.changeManager.warnOnce("ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager, and invasive is off, so its changes are refused; drop the Allow call or the Allowed setting")
		}
	}

	// corrupted halts the run: once a revert fails, no later suite may touch
	// the target.
	var corrupted, interrupted error
	for _, suite := range planned {
		if watch.requested() {
			interrupted = evaluationInterrupted("mob70")
			break
		}
		suite.stopRequested = watch.requested
		if v.changeManager != nil {
			suite.AddChangeManager(v.changeManager)
		}
		err := suite.Evaluate(v.ServiceName)
		if err != nil {
			v.config.Logger.Error(err.Error())
			// A suite that could not run is not a pass. Evaluate leaves Result at
			// NotRun when it fails before the assessment loop, and the error is
			// logged rather than returned, so without this the whole run exits
			// TestPass. Only fill an unset Result: a late failure (corrupted state)
			// happens after the loop, and that aggregate is the more specific answer.
			if suite.Result == gemara.NotRun {
				suite.Result = gemara.Unknown
			}
		}
		v.stampEvaluationLog(suite)
		v.Evaluation_Suites = append(v.Evaluation_Suites, suite)
		if suite.CorruptedState {
			corrupted = err
			v.config.Logger.Error("skipping the remaining catalogs", "after", suite.CatalogId)
			break
		}
		if watch.requested() {
			interrupted = evaluationInterrupted("mob70")
			break
		}
	}

	v.config.Logger.Trace("Mobilization complete")

	if !v.config.Write {
		// Do not write results if the user has blocked it
		return errors.Join(corrupted, interrupted, v.finalizeBenchmark(benchmarkStart))
	}
	// An interrupted run still writes what it evaluated.
	err = v.WriteResults()
	benchErr := v.finalizeBenchmark(benchmarkStart) // before exiting, append benchmark results if present
	if err != nil {
		return errors.Join(corrupted, interrupted, err)
	}
	return errors.Join(corrupted, interrupted, benchErr)
}

// planSuites resolves policy.catalogs to the suites this run evaluates, in
// policy.catalogs order and each once. An entry that matches no suite is logged
// and skipped, because a top-level policy may be shared by targets whose
// plugins have different catalogs. An entry that matches more than one is an
// error unless other entries plan every match: the plugin has the catalog, and
// skipping it would let the other entries pass a run that never evaluated it.
// It also returns every registered suite id for the log message and the
// no-match error.
func (v *EvaluationOrchestrator) planSuites() (planned []*EvaluationSuite, available []string, err error) {
	resolved, available := v.resolveCatalogs()
	for _, r := range resolved {
		switch r.problem {
		case catalogNotFound:
			// Logged at error level: the default level is error, and a run that
			// skips a requested catalog otherwise looks complete to the user.
			v.config.Logger.Error("requested catalog was not evaluated: it did not match any available suite", "requested", r.requested, "available", available)
		case catalogDuplicate:
			if r.suite != nil {
				v.config.Logger.Warn("requested catalog names a suite that already ran under another entry; skipping", "requested", r.requested, "suite", r.suite.CatalogId)
			}
		case "":
			planned = append(planned, r.suite)
		}
	}
	if err := ambiguousCatalogError(resolved); err != nil {
		return nil, available, err
	}
	return planned, available, nil
}

// Why a requested catalog was not planned.
const (
	catalogNotFound  = "not found"
	catalogAmbiguous = "ambiguous"
	catalogDuplicate = "duplicate"
)

// catalogResolution is what one policy.catalogs entry resolved to: a suite,
// or the reason none was planned for it.
type catalogResolution struct {
	requested string
	suite     *EvaluationSuite // the one suite the entry matched, if it matched one
	matched   []string         // every suite the entry matched
	problem   string           // "" when suite is planned
}

// resolveCatalogs matches each policy.catalogs entry to a suite, in order,
// and returns the ids of every suite the plugin offers. An entry that matches
// no suite is not found. One that matches only suites other entries plan is a
// duplicate, and one that matches several suites otherwise is ambiguous.
func (v *EvaluationOrchestrator) resolveCatalogs() (resolved []catalogResolution, available []string) {
	available = make([]string, 0, len(v.possibleSuites))
	for _, suite := range v.possibleSuites {
		available = append(available, suite.CatalogId)
	}

	seen := map[string]bool{}
	for _, catalog := range v.config.Policy.ControlCatalogs {
		r := catalogResolution{requested: catalog}
		matches := v.matchSuites(catalog)
		for _, s := range matches {
			r.matched = append(r.matched, s.CatalogId)
		}
		switch len(matches) {
		case 0:
			r.problem = catalogNotFound
		case 1:
			r.suite = matches[0]
			if seen[r.suite.CatalogId] {
				r.problem = catalogDuplicate
			}
			seen[r.suite.CatalogId] = true
		default:
			r.problem = catalogAmbiguous
		}
		resolved = append(resolved, r)
	}

	// Checked last, because a later entry may plan one of the matches.
	for i, r := range resolved {
		if r.problem == catalogAmbiguous && !slices.ContainsFunc(r.matched, func(id string) bool { return !seen[id] }) {
			resolved[i].problem = catalogDuplicate
		}
	}
	return resolved, available
}

// ambiguousCatalogError returns the error that stops a run with an ambiguous
// catalog entry, for the first such entry, or nil.
func ambiguousCatalogError(resolved []catalogResolution) error {
	for _, r := range resolved {
		if r.problem == catalogAmbiguous {
			return ambiguousCatalog(r.requested, r.matched, "mob61")
		}
	}
	return nil
}

// matchSuites resolves a policy.catalogs entry to registered suites. An exact
// suite id (a catalog id, or a full <namespace>/<id>@<version> coordinate) is
// the single match. Otherwise a bare <namespace>/<id> coordinate or a
// catalog's own metadata id matches every declared version of that catalog,
// and planSuites refuses more than one unless other entries plan them all.
func (v *EvaluationOrchestrator) matchSuites(requested string) []*EvaluationSuite {
	var matches []*EvaluationSuite
	for _, suite := range v.possibleSuites {
		if suite.CatalogId == requested {
			return []*EvaluationSuite{suite}
		}
		if strings.HasPrefix(suite.CatalogId, requested+"@") || (suite.catalog != nil && suite.catalog.Metadata.Id == requested) {
			matches = append(matches, suite)
		}
	}
	return matches
}

// stampEvaluationLog populates identity, provenance, and outcome on a suite's
// EvaluationLog after evaluation, so the log is self-describing and
// schema-valid when emitted standalone (output: gemara) rather than inside
// the Privateer orchestrator envelope. The Author metadata also feeds SARIF
// generation.
func (v *EvaluationOrchestrator) stampEvaluationLog(suite *EvaluationSuite) {
	description := fmt.Sprintf("Privateer evaluation of service '%s' against control catalog '%s'", v.ServiceName, suite.CatalogId)
	if suite.CorruptedState {
		// The gemara EvaluationLog schema has no corrupted-state field, so this
		// stable marker in the description is how a standalone log reports that
		// an invasive change failed to revert. Keep the marker text machine-matchable.
		description += "; corrupted-state: true (an invasive change failed to revert and the target may be in a bad state)"
	}

	// The author id is the grc.store publish coordinate when a Publisher is
	// declared, otherwise the plugin name.
	authorId := v.PluginName
	if v.Publisher != "" {
		authorId = fmt.Sprintf("%s/%s", v.Publisher, v.PluginName)
	}

	suite.EvaluationLog.Metadata = gemara.Metadata{
		Id:            fmt.Sprintf("%s_%s", v.ServiceName, suite.CatalogId),
		Type:          gemara.EvaluationLogArtifact,
		GemaraVersion: gemara.SchemaVersion,
		Date:          gemara.Datetime(time.Now().UTC().Format(time.RFC3339)),
		Description:   description,
		Author: gemara.Actor{
			Id:      authorId,
			Name:    v.PluginName,
			Type:    gemara.Software,
			Uri:     v.PluginUri,
			Version: v.PluginVersion,
		},
	}

	// Every control and requirement in the log uses CatalogId as its
	// reference-id, except imported ones, which use the id of the catalog
	// they were imported from. Declare each of those catalogs here with its
	// version, so a reader can tell which version of each was evaluated.
	if suite.catalog != nil {
		refs := []gemara.MappingReference{catalogReference(suite.CatalogId, suite.CatalogId, suite.catalog)}
		importedIds := make([]string, 0, len(suite.importedCatalogs))
		for id := range suite.importedCatalogs {
			importedIds = append(importedIds, id)
		}
		slices.Sort(importedIds)
		for _, id := range importedIds {
			imported := suite.importedCatalogs[id]
			refs = append(refs, catalogReference(id, imported.key, imported.catalog))
		}
		suite.EvaluationLog.Metadata.MappingReferences = refs
	}

	// The suite aggregates per-evaluation results; mirror that onto the log so
	// a standalone log carries its overall outcome.
	suite.EvaluationLog.Result = suite.Result

	target := gemara.Resource{
		Id:   v.ServiceName,
		Name: v.ServiceName,
		Type: gemara.Software,
	}
	if v.targetBuilder != nil {
		built := v.targetBuilder(v.config)
		if built.Id == "" {
			built.Id = target.Id
		}
		if built.Name == "" {
			built.Name = target.Name
		}
		if built.Type == gemara.InvalidEntityType {
			built.Type = target.Type
		}
		target = built
	}
	suite.EvaluationLog.Target = target
}

// toSARIF converts one suite's EvaluationLog to a SARIF document.
func (v *EvaluationOrchestrator) toSARIF(suite *EvaluationSuite) ([]byte, error) {
	if v.sarifConverter != nil {
		return v.sarifConverter(suite.EvaluationLog, suite.catalog)
	}
	return gemaraconv.EvaluationLog(suite.EvaluationLog).ToSARIF(gemaraconv.WithCatalog(suite.catalog))
}

// WriteResults writes the evaluation results to files in the configured output format.
func (v *EvaluationOrchestrator) WriteResults() error {

	// The orchestrator's Payload is typically very large and is only useful for tracing.
	// Omit it from results unless the user explicitly opts in via --include-payload.
	// The omitempty struct tag on Payload then drops the field entirely from yaml/json.
	// EvaluationSuite.payload is unexported and not serialized, so no per-suite cleanup is needed.
	// Snapshot-and-restore keeps WriteResults idempotent: callers that invoke it more than once,
	// or that inspect the orchestrator afterwards, still see the original payload.
	if !v.config.IncludePayload {
		saved := v.Payload
		v.Payload = nil
		defer func() { v.Payload = saved }()
	}

	var err error
	var result []byte
	switch v.config.Output {
	case "json":
		result, err = v.marshalEnvelope(json.Marshal)
		err = errMod(err, "wr10")
	case "yaml":
		result, err = v.marshalEnvelope(func(in any) ([]byte, error) { return yaml.Marshal(in) })
		err = errMod(err, "wr20")
	case "gemara":
		// Emit gemara-native EvaluationLog objects so results are directly
		// consumable by the wider gemara ecosystem. One log per suite is
		// produced; unlike the default formats this does not wrap them in
		// Privateer's orchestrator envelope.
		result, err = v.marshalGemara()
		err = errMod(err, "wr25")
	case "sarif":
		sarifDocs := make([][]byte, 0, len(v.Evaluation_Suites))
		for _, suite := range v.Evaluation_Suites {
			sarifBytes, sarifErr := v.toSARIF(suite)
			if sarifErr != nil {
				err = errMod(fmt.Errorf("catalog %q: %w", suite.CatalogId, sarifErr), "wr27")
				break
			}
			sarifDocs = append(sarifDocs, sarifBytes)
		}
		if err == nil {
			result, err = mergeSARIF(sarifDocs)
			err = errMod(err, "wr26")
		}
	case "junit":
		// JUnit XML lets CI systems that read test reports show each
		// requirement as a test case.
		result, err = v.marshalJUnit()
		err = errMod(err, "wr28")
	case "markdown":
		// A summary for people, such as a CI job summary or a pull request
		// comment, rather than for tools.
		result = v.marshalMarkdown()
	default:
		err = fmt.Errorf("output type '%s' is not supported. Supported types are 'json', 'yaml', 'sarif', 'gemara', 'junit', and 'markdown'", v.config.Output)
		err = errMod(err, "wr30")
	}
	if err != nil {
		return WRITE_FAILED(v.PluginName, err.Error(), "wr40")
	}
	err = v.writeResultsToFile(v.ServiceName, result, v.config.Output)
	if err != nil {
		return WRITE_FAILED(v.ServiceName, err.Error(), "wr60")
	}

	return nil
}

// marshalEnvelope encodes the orchestrator envelope written for output json
// or yaml. With --include-payload the envelope carries the payload, which is
// whatever the plugin's loader returned and can hold values the encoder cannot
// write, such as an *http.Client or a func. Failing on it would write no
// results at all and fail a run whose controls all passed, so the results are
// written without the payload and the log says why. An envelope that cannot be
// encoded even without the payload is still an error.
func (v *EvaluationOrchestrator) marshalEnvelope(marshal func(any) ([]byte, error)) ([]byte, error) {
	result, err := marshal(v)
	if err == nil || v.Payload == nil {
		return result, err
	}
	saved := v.Payload
	v.Payload = nil
	defer func() { v.Payload = saved }()
	result, withoutErr := marshal(v)
	if withoutErr != nil {
		return nil, withoutErr
	}
	// Error level: the default log level is error, and the user asked for a
	// payload that is not in the results.
	v.config.Logger.Error("include-payload: the payload cannot be written to the results, so they are written without it", "output", v.config.Output, "reason", err.Error())
	return result, nil
}

// mergeSARIF combines per-suite SARIF documents into one SARIF document with
// one run per input run, in input order. The $schema and version come from
// the first document. Each run keeps its own tool.driver, so rules stay scoped
// to the results that reference them. With no documents it returns a valid
// SARIF document with an empty runs array.
func mergeSARIF(docs [][]byte) ([]byte, error) {
	merged := gemaraconv.SarifReport{Runs: []gemaraconv.Run{}}
	for i, doc := range docs {
		var report gemaraconv.SarifReport
		if err := json.Unmarshal(doc, &report); err != nil {
			return nil, fmt.Errorf("parsing SARIF document %d: %w", i, err)
		}
		if i == 0 {
			merged.Schema = report.Schema
			merged.Version = report.Version
		}
		merged.Runs = append(merged.Runs, report.Runs...)
	}
	if len(docs) == 0 {
		// gemaraconv exports no constants for $schema and version, so take
		// them from the converter's output for an empty log.
		empty, err := gemaraconv.ToSARIF(gemara.EvaluationLog{})
		if err != nil {
			return nil, fmt.Errorf("building empty SARIF document: %w", err)
		}
		var header gemaraconv.SarifReport
		if err := json.Unmarshal(empty, &header); err != nil {
			return nil, fmt.Errorf("parsing empty SARIF document: %w", err)
		}
		merged.Schema = header.Schema
		merged.Version = header.Version
	}
	return json.Marshal(merged)
}

// marshalGemara serializes the run as gemara-native EvaluationLog objects.
// Each evaluation suite contributes one EvaluationLog. Output is always a list,
// even for a single suite, so downstream gemara consumers can parse uniformly.
func (v *EvaluationOrchestrator) marshalGemara() ([]byte, error) {
	logs := make([]gemara.EvaluationLog, 0, len(v.Evaluation_Suites))
	for _, suite := range v.Evaluation_Suites {
		log := suite.EvaluationLog
		log.Evaluations = slices.Clone(log.Evaluations)
		for i, source := range log.Evaluations {
			if source == nil {
				continue
			}
			evaluation := *source
			evaluation.AssessmentLogs = slices.Clone(evaluation.AssessmentLogs)
			for j, assessment := range evaluation.AssessmentLogs {
				evaluation.AssessmentLogs[j] = gemaraOutputAssessment(assessment)
			}
			log.Evaluations[i] = &evaluation
		}
		logs = append(logs, log)
	}
	return yaml.Marshal(logs)
}

// Gemara requires strings in steps. Describe nil entries in a report-only copy
// so the original assessment still reflects the registered steps.
func gemaraOutputAssessment(assessment *gemara.AssessmentLog) *gemara.AssessmentLog {
	if assessment == nil || !slices.ContainsFunc(assessment.Steps, func(step gemara.AssessmentStep) bool { return step == nil }) {
		return assessment
	}
	output := *assessment
	output.Steps = slices.Clone(assessment.Steps)
	for i, step := range output.Steps {
		if step == nil {
			output.Steps[i] = gemara.NamedStep("Assessment step is nil", nil)
		}
	}
	return &output
}

func (v *EvaluationOrchestrator) writeResultsToFile(serviceName string, result []byte, extension string) error {
	// gemara output is YAML-encoded, junit output is XML and markdown files end
	// in .md. Write them with those extensions so tooling recognizes the format.
	switch extension {
	case "gemara":
		extension = "yaml"
	case "junit":
		extension = "xml"
	case "markdown":
		extension = "md"
	}
	if !strings.Contains(extension, ".") {
		extension = fmt.Sprintf(".%s", extension)
	}
	// The target's name is the user's, and "owner/repo" is a natural one. It
	// names one directory and one file, so a separator in it must not make
	// either a path.
	name := utils.SafeFileName(serviceName)
	dir := path.Join(v.config.WriteDirectory, name)
	filename := fmt.Sprintf("%s%s", name, extension)
	filepath := path.Join(dir, filename)

	v.config.Logger.Trace("Writing results", "filepath", filepath)

	// Create log file and directory if it doesn't exist
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		err = os.MkdirAll(dir, utils.DirPermissions)
		if err != nil {
			v.config.Logger.Error("Error creating directory", "directory", dir)
			return err
		}
		v.config.Logger.Warn("write directory for this plugin created for results, but should have been created when initializing logs", "directory", dir)
	}

	// A rewrite into a directory a previous run used must not destroy that run's
	// results before the new ones exist: truncating in place leaves an empty or
	// partial file if the run is killed or the disk fills mid-write, and a
	// reader (CI, pvtr's summary) can see it. Write a temporary file and rename it.
	if err := utils.ReplaceFileAtomic(filepath, result, 0o640); err != nil {
		v.config.Logger.Error("Error writing results", "filepath", filepath)
		return err
	}
	return nil
}

// loadPayload loads the payload data to be referenced in assessments by the
// given suites, the ones this run evaluates. The orchestrator loader runs once
// and every suite without a loader of its own gets its payload. A suite's own
// loader runs once for that suite, and only if that suite is in the list, even
// when another suite or AddLoader uses the same loader.
func (v *EvaluationOrchestrator) loadPayload(suites []*EvaluationSuite) (err error) {
	// A suite not in this run keeps no payload, including one from an earlier
	// Mobilize, so apiCallsReported counts only what this run loaded.
	for _, suite := range v.possibleSuites {
		suite.payload = nil
	}
	v.suitePayloads = nil

	if v.loader != nil {
		start := time.Now()
		data, err := v.loader(v.config)
		v.recordLoader("orchestrator", v.loader, time.Since(start))
		if err != nil {
			return err
		}
		v.Payload = data
	}
	for _, suite := range suites {
		if suite.loader != nil {
			start := time.Now()
			data, err := suite.loader(v.config)
			v.recordLoader("suite:"+suite.CatalogId, suite.loader, time.Since(start))
			if err != nil {
				return err
			}
			suite.payload = data
			v.suitePayloads = append(v.suitePayloads, data)
		} else {
			suite.payload = v.Payload
		}
	}
	return nil
}

func (v *EvaluationOrchestrator) setupConfig() {
	if v.config == nil {
		c := config.NewConfig(v.requiredVars)
		v.config = &c

		// Update all existing suites to point to the new config
		for _, suite := range v.possibleSuites {
			suite.config = v.config
		}
	}
}

// catalogReference describes a catalog for an evaluation log's
// mapping-references, under the id the log's entries use. Older catalogs have
// no title, so it falls back to the id. A grc.store catalog is stored under
// its coordinate (ns/id@version); when its metadata has no version, the
// coordinate's version is the one that was evaluated.
func catalogReference(id, key string, catalog *gemara.ControlCatalog) gemara.MappingReference {
	title := catalog.Title
	if title == "" {
		title = id
	}
	version := catalog.Metadata.Version
	if version == "" {
		if c, err := ParseCatalogCoordinate(key); err == nil {
			version = c.Version
		}
	}
	return gemara.MappingReference{Id: id, Title: title, Version: version}
}
