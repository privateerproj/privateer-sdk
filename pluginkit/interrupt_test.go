package pluginkit

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/gemaraproj/go-gemara"
	hclog "github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

// fakeInterrupt replaces the signal subscription for one test. send delivers
// an interrupt to the watch and returns once the watch has recorded it.
type fakeInterrupt struct {
	mu       sync.Mutex
	ch       chan<- os.Signal
	recorded chan struct{}
	once     sync.Once
}

func useFakeInterrupt(t *testing.T) *fakeInterrupt {
	t.Helper()
	f := &fakeInterrupt{recorded: make(chan struct{})}
	notify, stop := notifyInterrupt, stopInterrupt
	notifyInterrupt = func(ch chan<- os.Signal) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.ch = ch
	}
	// The watch unsubscribes right after it records the interrupt, so that
	// is when send may return.
	stopInterrupt = func(chan<- os.Signal) { f.once.Do(func() { close(f.recorded) }) }
	t.Cleanup(func() { notifyInterrupt, stopInterrupt = notify, stop })
	return f
}

func (f *fakeInterrupt) send(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	ch := f.ch
	f.mu.Unlock()
	if ch == nil {
		t.Fatal("nothing is watching for an interrupt")
	}
	ch <- os.Interrupt
	<-f.recorded
}

// twoControlCatalog is the test catalog with a second control, so a test can
// see a control that an interrupt left out.
func twoControlCatalog(id string) *gemara.ControlCatalog {
	cat := getTestCatalogWithID(id)
	second := cat.Controls[0]
	second.Id = "CCC.Core.C02"
	second.AssessmentRequirements = []gemara.AssessmentRequirement{second.AssessmentRequirements[0]}
	second.AssessmentRequirements[0].Id = "CCC.Core.C02.TR01"
	cat.Controls = append(cat.Controls, second)
	return cat
}

// interruptRun sets up an invasive run of the catalogs in ids, each with two
// controls. The first control's step applies a change, calls during and
// returns first; every other step counts itself in later.
type interruptRun struct {
	o        *EvaluationOrchestrator
	cm       *ChangeManager
	reverted *bool
	later    *int
	first    *gemara.Result
	log      *bytes.Buffer
}

func newInterruptRun(t *testing.T, revertErr error, during func(), ids ...string) interruptRun {
	t.Helper()
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Invasive = true
	cfg.Policy.ControlCatalogs = ids
	r := interruptRun{reverted: new(bool), later: new(int), first: new(gemara.Result), log: &bytes.Buffer{}}
	*r.first = gemara.Passed
	cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: r.log, Level: hclog.Error})

	r.cm = &ChangeManager{}
	change := Change{TargetName: "repo", Description: "turn on a setting"}
	change.AddFunctions(goodApplyFunc, func(any) error {
		*r.reverted = revertErr == nil
		return revertErr
	})
	r.cm.AddChange("setting", change)

	first := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		if ok, _ := r.cm.Apply("setting", "", nil); !ok {
			t.Errorf("the step could not apply its change")
		}
		during()
		return *r.first, "applied the setting", gemara.High
	}
	counted := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		*r.later++
		return gemara.Passed, "ran", gemara.High
	}

	r.o = &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg}
	for i, id := range ids {
		cat := twoControlCatalog(id)
		steps := map[string][]gemara.AssessmentStep{
			"CCC.Core.C01.TR01": {counted},
			"CCC.Core.C02.TR01": {counted},
		}
		if i == 0 {
			steps["CCC.Core.C01.TR01"] = []gemara.AssessmentStep{first}
		}
		r.o.possibleSuites = append(r.o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat, config: cfg, steps: steps})
	}
	r.o.AddChangeManager(r.cm)
	return r
}

// An interrupt during a control lets that control finish, then reverts its
// change, leaves the remaining controls and catalogs out and exits Aborted.
func TestMobilize_InterruptStopsAfterTheCurrentControl(t *testing.T) {
	f := useFakeInterrupt(t)
	r := newInterruptRun(t, nil, func() { f.send(t) }, "cat-a", "cat-b")

	err := r.o.Mobilize()
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("Mobilize returned %v, want an interrupted run", err)
	}
	if code := ExitCodeFor(r.o, err); code != shared.Aborted {
		t.Errorf("exit code = %d, want Aborted (%d)", code, shared.Aborted)
	}
	if !*r.reverted {
		t.Error("the change applied before the interrupt was not reverted")
	}
	if *r.later != 0 {
		t.Errorf("%d steps ran after the interrupt, want none", *r.later)
	}
	if len(r.o.Evaluation_Suites) != 1 {
		t.Fatalf("%d suites evaluated, want only the one that was running", len(r.o.Evaluation_Suites))
	}
	evals := r.o.Evaluation_Suites[0].EvaluationLog.Evaluations
	if len(evals) != 2 || evals[0].Result != gemara.Passed || evals[1].Result != gemara.NotRun {
		results := make([]string, len(evals))
		for i, e := range evals {
			results[i] = e.Result.String()
		}
		t.Errorf("control results = %v, want [Passed, Not Run]", results)
	}
	if !strings.Contains(r.log.String(), "interrupted: finishing the current control") {
		t.Errorf("log does not say the run was interrupted:\n%s", r.log.String())
	}
}

// An interrupt during the last catalog still marks the run Aborted: the
// controls it left out must not read as a pass.
func TestMobilize_InterruptInTheLastCatalogIsAborted(t *testing.T) {
	f := useFakeInterrupt(t)
	r := newInterruptRun(t, nil, func() { f.send(t) }, "cat-a")
	err := r.o.Mobilize()
	if code := ExitCodeFor(r.o, err); code != shared.Aborted {
		t.Errorf("exit code = %d (err %v), want Aborted", code, err)
	}
	if *r.later != 0 || !*r.reverted {
		t.Errorf("later steps = %d, reverted = %v; want none run and the change reverted", *r.later, *r.reverted)
	}
}

// A catalog the interrupt cut short is not a pass, even when every control
// that ran passed: its result, and its log's, is Unknown, so the results file
// alone does not read as a pass. A failure found before the interrupt stays
// Failed.
func TestMobilize_InterruptedCatalogIsNotAPass(t *testing.T) {
	for _, tc := range []struct {
		first gemara.Result
		want  gemara.Result
	}{
		{gemara.Passed, gemara.Unknown},
		{gemara.NeedsReview, gemara.Unknown},
		{gemara.Failed, gemara.Failed},
	} {
		t.Run(tc.first.String(), func(t *testing.T) {
			f := useFakeInterrupt(t)
			r := newInterruptRun(t, nil, func() { f.send(t) }, "cat-a")
			*r.first = tc.first
			_ = r.o.Mobilize()
			if len(r.o.Evaluation_Suites) != 1 {
				t.Fatalf("%d suites evaluated, want 1", len(r.o.Evaluation_Suites))
			}
			suite := r.o.Evaluation_Suites[0]
			if suite.Result != tc.want || suite.EvaluationLog.Result != tc.want {
				t.Errorf("suite result = %v, log result = %v; want %v", suite.Result, suite.EvaluationLog.Result, tc.want)
			}
			if !strings.Contains(r.log.String(), "remaining controls are Not Run") {
				t.Errorf("log does not say the catalog was cut short:\n%s", r.log.String())
			}
		})
	}
}

// An interrupt a served plugin received before Mobilize, while it waited for
// Start or loaded its config, stops the run before the payload loads.
func TestMobilize_InterruptBeforeTheRunRunsNothing(t *testing.T) {
	useFakeInterrupt(t)
	before := interruptedBefore
	interruptedBefore = func() bool { return true }
	t.Cleanup(func() { interruptedBefore = before })

	r := newInterruptRun(t, nil, func() { t.Error("a step ran after the interrupt") }, "cat-a")
	r.o.AddLoader(func(*config.Config) (any, error) {
		t.Error("the payload loaded after the interrupt")
		return "payload", nil
	})
	err := r.o.Mobilize()
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("Mobilize returned %v, want an interrupted run", err)
	}
	if code := ExitCodeFor(r.o, err); code != shared.Aborted {
		t.Errorf("exit code = %d, want Aborted", code)
	}
	if len(r.o.Evaluation_Suites) != 0 {
		t.Errorf("%d suites evaluated, want none", len(r.o.Evaluation_Suites))
	}
	if !strings.Contains(r.log.String(), "interrupted before the run started") {
		t.Errorf("log does not say the run was interrupted:\n%s", r.log.String())
	}
}

// A run that is not interrupted is unchanged: every control and catalog runs.
func TestMobilize_WithoutInterruptRunsEverything(t *testing.T) {
	useFakeInterrupt(t)
	r := newInterruptRun(t, nil, func() {}, "cat-a", "cat-b")
	if err := r.o.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}
	if *r.later != 3 {
		t.Errorf("%d later steps ran, want 3", *r.later)
	}
	if code := ExitCodeFor(r.o, nil); code != shared.TestPass {
		t.Errorf("exit code = %d, want TestPass", code)
	}
}

// A revert that fails during an interrupted run is the worse outcome: the
// target may be left changed, so the exit code is InternalError, not Aborted.
func TestMobilize_InterruptWithFailedRevertIsInternalError(t *testing.T) {
	f := useFakeInterrupt(t)
	r := newInterruptRun(t, errors.New("revert failed"), func() { f.send(t) }, "cat-a", "cat-b")
	err := r.o.Mobilize()
	if !errors.Is(err, ErrRuntime) {
		t.Fatalf("Mobilize returned %v, want the corruption", err)
	}
	if code := ExitCodeFor(r.o, err); code != shared.InternalError {
		t.Errorf("exit code = %d, want InternalError (%d)", code, shared.InternalError)
	}
}

// An interrupt that arrives before any suite starts, while the payload loads,
// runs no step at all.
func TestMobilize_InterruptWhileLoadingRunsNoStep(t *testing.T) {
	f := useFakeInterrupt(t)
	r := newInterruptRun(t, nil, func() { t.Error("a step ran after the interrupt") }, "cat-a")
	r.o.AddLoader(func(*config.Config) (any, error) {
		f.send(t)
		return "payload", nil
	})
	err := r.o.Mobilize()
	if code := ExitCodeFor(r.o, err); code != shared.Aborted {
		t.Errorf("exit code = %d (err %v), want Aborted", code, err)
	}
	if len(r.o.Evaluation_Suites) != 0 {
		t.Errorf("%d suites evaluated, want none", len(r.o.Evaluation_Suites))
	}
}

func TestExitCodeFor_Interrupted(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"interrupted", evaluationInterrupted("t1"), shared.Aborted},
		{"interrupted and corrupted", errors.Join(CORRUPTION_FOUND("t2"), evaluationInterrupted("t3")), shared.InternalError},
		{"interrupted and a write failed", errors.Join(evaluationInterrupted("t4"), WRITE_FAILED("p", "disk full", "t5")), shared.InternalError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExitCodeFor(&EvaluationOrchestrator{}, tc.err); got != tc.want {
				t.Errorf("ExitCodeFor = %d, want %d", got, tc.want)
			}
		})
	}
}
