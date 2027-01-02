package pluginkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"reflect"
	"runtime"
	"time"

	"github.com/privateerproj/privateer-sdk/utils"
)

// BenchmarkFileName is the report's fixed name, written into
// <write-directory>/<service>/ and located by the harness after a run.
const BenchmarkFileName = "benchmark.json"

// BenchmarkSchema identifies the benchmark report format for machine consumers.
const BenchmarkSchema = "privateer-benchmark/v1"

// APICallReporter is an optional interface a plugin may implement to
// report its cumulative external API-call count.
type APICallReporter interface {
	APICallCount() int
}

type BenchmarkReport struct {
	Schema        string `json:"schema" yaml:"schema"`
	PluginName    string `json:"plugin-name" yaml:"plugin-name"`
	PluginVersion string `json:"plugin-version" yaml:"plugin-version"`
	ServiceName   string `json:"service-name" yaml:"service-name"`

	Loaders         []LoaderTiming `json:"loaders" yaml:"loaders"`
	Suites          []SuiteTiming  `json:"suites" yaml:"suites"`
	TotalDurationNs int64          `json:"total-duration-ns" yaml:"total-duration-ns"`
	APICalls        *int           `json:"api-calls,omitempty" yaml:"api-calls,omitempty"`
	WallClockNs     int64          `json:"wall-clock-ns,omitempty" yaml:"wall-clock-ns,omitempty"`
}

// LoaderTiming times one DataLoader invocation.
type LoaderTiming struct {
	// Scope is "orchestrator" or "suite:<catalog-id>".
	Scope      string `json:"scope" yaml:"scope"`
	Func       string `json:"func" yaml:"func"`
	DurationNs int64  `json:"duration-ns" yaml:"duration-ns"`
}

// SuiteTiming times one evaluation suite and its executed steps.
type SuiteTiming struct {
	CatalogId  string       `json:"catalog-id" yaml:"catalog-id"`
	DurationNs int64        `json:"duration-ns" yaml:"duration-ns"`
	Steps      []StepTiming `json:"steps" yaml:"steps"`
}

// StepTiming times one executed assessment step; steps that never ran produce no entry.
type StepTiming struct {
	ControlId     string `json:"control-id" yaml:"control-id"`
	RequirementId string `json:"requirement-id" yaml:"requirement-id"`
	StepIndex     int    `json:"step-index" yaml:"step-index"`
	Step          string `json:"step" yaml:"step"`
	Result        string `json:"result" yaml:"result"`
	DurationNs    int64  `json:"duration-ns" yaml:"duration-ns"`
}

// funcName resolves a function value's symbol name, as gemara names steps.
func funcName(fn any) string {
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() {
		return "<unknown function>"
	}
	f := runtime.FuncForPC(v.Pointer())
	if f == nil {
		return "<unknown function>"
	}
	return f.Name()
}

// recordLoader appends a loader timing when benchmark mode is active.
func (v *EvaluationOrchestrator) recordLoader(scope string, loader DataLoader, d time.Duration) {
	if v.benchmark == nil {
		return
	}
	v.benchmark.Loaders = append(v.benchmark.Loaders, LoaderTiming{
		Scope:      scope,
		Func:       funcName(loader),
		DurationNs: d.Nanoseconds(),
	})
}

// apiCallsReported sums the APICallReporter counts, false when none report.
func (v *EvaluationOrchestrator) apiCallsReported() (int, bool) {
	var total int
	var found bool
	seen := make(map[uintptr]struct{})
	counters := make(map[*APICallCounter]struct{})
	add := func(payload any) {
		if payload == nil {
			return
		}
		if shared, ok := payload.(interface{ counter() *APICallCounter }); ok {
			if c := shared.counter(); c != nil {
				if _, ok := counters[c]; ok {
					return
				}
				counters[c] = struct{}{}
			}
		}
		val := reflect.ValueOf(payload)
		if val.Kind() == reflect.Pointer || val.Kind() == reflect.UnsafePointer {
			ptr := val.Pointer()
			if _, ok := seen[ptr]; ok {
				return
			}
			seen[ptr] = struct{}{}
		}
		if reporter, ok := payload.(APICallReporter); ok {
			total += reporter.APICallCount()
			found = true
		}
	}

	add(v.Payload)
	// Each payload a suite loader returned in this run. A loader that
	// fetches once, such as one wrapped in a sync.Once, hands every suite
	// the same payload. The checks above count that payload once: by its
	// pointer, or, for a value that embeds *APICallCounter as APICallCounter
	// documents, by its counter. Suites without a loader use v.Payload,
	// counted above.
	for _, payload := range v.suitePayloads {
		add(payload)
	}
	return total, found
}

// BenchmarkReportPath returns where a run of service writes its benchmark
// report under writeDir. The writer and the harness that reads the report both
// use it, so they cannot disagree about a target whose name is not one plain
// path element; see utils.SafeFileName.
func BenchmarkReportPath(writeDir, service string) string {
	return path.Join(writeDir, utils.SafeFileName(service), BenchmarkFileName)
}

// finalizeBenchmark completes and writes the report to
// <write-directory>/<service>/benchmark.json
// ignores --write=false
func (v *EvaluationOrchestrator) finalizeBenchmark(start time.Time) error {
	if v.benchmark == nil {
		return nil
	}
	v.benchmark.ServiceName = v.ServiceName
	for _, suite := range v.Evaluation_Suites {
		v.benchmark.Suites = append(v.benchmark.Suites, SuiteTiming{
			CatalogId:  suite.CatalogId,
			DurationNs: suite.durationNs,
			Steps:      suite.stepTimings,
		})
	}

	// This makes an unreported value nil instead of zero
	if calls, ok := v.apiCallsReported(); ok {
		v.benchmark.APICalls = &calls
	}
	v.benchmark.TotalDurationNs = time.Since(start).Nanoseconds()

	data, err := json.MarshalIndent(v.benchmark, "", "  ")
	if err != nil {
		return BENCHMARK_WRITE_FAILED(err, "fb10")
	}
	filepath := BenchmarkReportPath(v.config.WriteDirectory, v.ServiceName)
	dir := path.Dir(filepath)
	if err := os.MkdirAll(dir, utils.DirPermissions); err != nil {
		return BENCHMARK_WRITE_FAILED(fmt.Errorf("creating %s: %w", dir, err), "fb20")
	}
	if err := utils.ReplaceFileAtomic(filepath, data, 0o640); err != nil {
		return BENCHMARK_WRITE_FAILED(fmt.Errorf("writing %s: %w", filepath, err), "fb30")
	}
	return nil
}
