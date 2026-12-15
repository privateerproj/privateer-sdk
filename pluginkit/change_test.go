package pluginkit

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"
)

var (
	// Functions
	goodApplyFunc = func(interface{}) (interface{}, error) {
		return "applied_result", nil
	}
	goodRevertFunc = func(interface{}) error {
		return nil
	}
	badApplyFunc = func(interface{}) (interface{}, error) {
		return nil, errors.New("apply error")
	}
	badRevertFunc = func(interface{}) error {
		return errors.New("revert error")
	}
)

func pendingChange() Change {
	return Change{
		TargetName:  "pendingChange",
		Description: "description placeholder",
		applyFunc:   goodApplyFunc,
		revertFunc:  goodRevertFunc,
	}
}

func appliedNotRevertedChange() Change {
	return Change{
		TargetName:  "appliedNotRevertedChange",
		Description: "description placeholder",
		applyFunc:   goodApplyFunc,
		revertFunc:  goodRevertFunc,
		Applied:     true,
	}
}
func badApplyChange() Change {
	return Change{
		TargetName:  "badApplyChange",
		Description: "description placeholder",
		applyFunc:   badApplyFunc,
		revertFunc:  goodRevertFunc,
	}
}
func badRevertChange() Change {
	return Change{
		TargetName:  "badRevertChange",
		Description: "description placeholder",
		applyFunc:   goodApplyFunc,
		revertFunc:  badRevertFunc,
	}
}
func noApplyChange() Change {
	return Change{
		TargetName:  "noApplyChange",
		Description: "description placeholder",
		revertFunc:  goodRevertFunc,
	}
}
func noFuncsChange() Change {
	return Change{
		TargetName:  "noFuncsChange",
		Description: "description placeholder",
	}
}

// Test functions for Change
func TestChange_Apply(t *testing.T) {
	tests := []struct {
		name            string
		change          Change
		targetName      string
		changeInput     interface{}
		expectedSuccess bool
		expectedApplied bool
	}{
		{
			name:            "Successful apply",
			change:          pendingChange(),
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: true,
			expectedApplied: true,
		},
		{
			name:            "Apply with bad function",
			change:          badApplyChange(),
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: false,
			expectedApplied: false,
		},
		{
			name:            "Apply already applied change",
			change:          appliedNotRevertedChange(),
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: true,
			expectedApplied: true,
		},
		{
			name:            "Apply missing apply function",
			change:          noApplyChange(),
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: false,
			expectedApplied: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			success, _ := tt.change.apply(tt.targetName, tt.changeInput)
			if success != tt.expectedSuccess {
				t.Errorf("apply() success = %v, expected %v", success, tt.expectedSuccess)
			}
			if tt.change.Applied != tt.expectedApplied {
				t.Errorf("Applied = %v, expected %v", tt.change.Applied, tt.expectedApplied)
			}
		})
	}
}

func TestChange_Revert(t *testing.T) {
	tests := []struct {
		name             string
		change           Change
		data             interface{}
		expectedReverted bool
		expectedBadState bool
	}{
		{
			name:             "Successful revert",
			change:           appliedNotRevertedChange(),
			data:             "test-data",
			expectedReverted: true,
			expectedBadState: false,
		},
		{
			name:             "Revert not applied change",
			change:           pendingChange(),
			data:             "test-data",
			expectedReverted: false,
			expectedBadState: false,
		},
		{
			name:             "Revert with bad function",
			change:           badRevertChange(),
			data:             "test-data",
			expectedReverted: false,
			expectedBadState: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Make sure the change is applied first for revert tests
			if tt.change.TargetName == "badRevertChange" {
				tt.change.Applied = true
			}

			tt.change.revert(tt.data)

			if tt.change.Reverted != tt.expectedReverted {
				t.Errorf("Reverted = %v, expected %v", tt.change.Reverted, tt.expectedReverted)
			}
			if tt.change.CorruptedState != tt.expectedBadState {
				t.Errorf("CorruptedState = %v, expected %v", tt.change.CorruptedState, tt.expectedBadState)
			}
		})
	}
}

func TestNewChange(t *testing.T) {
	targetName := "test-target"
	description := "test description"
	targetObject := "test-object"

	change := Change{
		TargetName:   targetName,
		Description:  description,
		TargetObject: targetObject,
	}

	change.AddFunctions(goodApplyFunc, goodRevertFunc)

	if change.TargetName != targetName {
		t.Errorf("TargetName = %v, expected %v", change.TargetName, targetName)
	}
	if change.Description != description {
		t.Errorf("Description = %v, expected %v", change.Description, description)
	}
	if change.TargetObject != targetObject {
		t.Errorf("TargetObject = %v, expected %v", change.TargetObject, targetObject)
	}
}

// Test functions for ChangeManager
func TestChangeManager_Allow(t *testing.T) {
	cm := &ChangeManager{}
	if cm.Allowed {
		t.Error("ChangeManager should not be allowed by default")
	}

	cm.Allow()
	if !cm.Allowed {
		t.Error("ChangeManager should be allowed after calling Allow()")
	}

	// Allow is deprecated but still permits changes, as it always has.
	cm.AddChange("c", pendingChange())
	if !cm.Permitted() {
		t.Error("Permitted() is false after Allow()")
	}
	if ok, _ := cm.Apply("c", "target", nil); !ok {
		t.Error("Apply failed after Allow(); the deprecated Allow must still permit changes")
	}
	cm.CorruptedState = true
	if cm.Permitted() {
		t.Error("Permitted() is true while Apply refuses every change for corruption")
	}
	if ok, _ := cm.Apply("c", "target", nil); ok {
		t.Error("Apply ran a change on a corrupted target")
	}
}

func TestChangeManager_Permitted(t *testing.T) {
	for _, tc := range []struct {
		name       string
		permitted  bool
		allowed    bool
		registered bool
		corrupted  bool
		want       bool
	}{
		{"neither", false, false, false, false, false},
		{"the SDK permitted it", true, false, false, false, true},
		{"the deprecated Allowed", false, true, false, false, true},
		{"permitted but corrupted", true, false, false, true, false},
		{"allowed but corrupted", false, true, false, true, false},
		{"registered, Allowed only", false, true, true, false, false},
		{"registered and permitted", true, true, true, false, true},
		{"registered, permitted but corrupted", true, false, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm := &ChangeManager{permitted: tc.permitted, Allowed: tc.allowed, registered: tc.registered, CorruptedState: tc.corrupted}
			cm.AddChange("c", pendingChange())
			if got := cm.Permitted(); got != tc.want {
				t.Errorf("Permitted() = %v, want %v", got, tc.want)
			}
			var ok bool
			captureStderr(t, func() { ok, _ = cm.Apply("c", "target", nil) })
			if ok != tc.want {
				t.Errorf("Apply succeeded = %v, but Permitted() = %v", ok, tc.want)
			}
		})
	}
}

// TestChangeManager_RegisteredIgnoresAllow covers a change manager a plugin
// registered with AddChangeManager and also marked with the deprecated Allow:
// Allow must not let it apply changes outside an invasive run, for example
// from a loader before Mobilize attaches it.
func TestChangeManager_RegisteredIgnoresAllow(t *testing.T) {
	for name, allow := range map[string]func(cm *ChangeManager){
		"Allow before AddChangeManager": func(cm *ChangeManager) {
			cm.Allow()
			(&EvaluationOrchestrator{}).AddChangeManager(cm)
		},
		"Allow after AddChangeManager": func(cm *ChangeManager) {
			(&EvaluationOrchestrator{}).AddChangeManager(cm)
			cm.Allow()
		},
		"Allowed set directly": func(cm *ChangeManager) {
			(&EvaluationOrchestrator{}).AddChangeManager(cm)
			cm.Allowed = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			cm := &ChangeManager{}
			applied := 0
			change := pendingChange()
			change.AddFunctions(func(any) (any, error) { applied++; return nil, nil }, func(any) error { return nil })
			cm.AddChange("c", change)
			var ok bool
			stderr := captureStderr(t, func() {
				allow(cm)
				ok, _ = cm.Apply("c", "target", nil)
			})
			if ok || applied != 0 || cm.Permitted() {
				t.Errorf("a registered manager applied a change on Allow alone: ok=%v applied=%d Permitted=%v", ok, applied, cm.Permitted())
			}
			if !strings.Contains(stderr, "change refused") || strings.Contains(stderr, "change applied only because") {
				t.Errorf("want the refusal, not the Allow line:\n%s", stderr)
			}
		})
	}
	t.Run("a nil manager", func(t *testing.T) {
		o := &EvaluationOrchestrator{}
		o.AddChangeManager(nil)
		if o.changeManager != nil {
			t.Errorf("changeManager = %v, want nil", o.changeManager)
		}
	})
}

// captureStderr runs fn with os.Stderr pointed at a temp file and returns
// what fn wrote there.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stderr
	os.Stderr = stderr
	defer func() { os.Stderr = prev }()
	fn()
	data, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestChangeManager_WarnsOnStderr covers a change manager the SDK never
// attached: the deprecated Allow and a refused Apply write "[WARN]" lines to
// the os.Stderr in place at call time, each once per manager however often it
// happens. Whether the user sees a line written before Serve depends on the
// host's log level; this test only checks what is written.
func TestChangeManager_WarnsOnStderr(t *testing.T) {
	for _, tc := range []struct {
		name    string
		calls   func(t *testing.T, cm *ChangeManager)
		applied bool
		want    []string
	}{
		{
			// Allow and the Apply it permits log different lines, so a plugin
			// that calls Allow in main, before Serve, still gets one through
			// from Apply.
			name: "Allow, then Apply",
			calls: func(t *testing.T, cm *ChangeManager) {
				cm.Allow()
				cm.Allow()
			},
			applied: true,
			want: []string{
				"ChangeManager.Allow and Allowed are deprecated and will stop permitting changes in a future major release",
				"change applied only because the deprecated ChangeManager.Allow or Allowed permits it",
			},
		},
		{
			name:    "Allowed set directly",
			calls:   func(t *testing.T, cm *ChangeManager) { cm.Allowed = true },
			applied: true,
			want:    []string{"change applied only because the deprecated ChangeManager.Allow or Allowed permits it; register the change manager with EvaluationOrchestrator.AddChangeManager and set invasive"},
		},
		{
			name:    "neither",
			calls:   func(t *testing.T, cm *ChangeManager) {},
			applied: false,
			want:    []string{"or Apply ran before Mobilize attached it (for example from a loader)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm := &ChangeManager{}
			cm.AddChange("c", pendingChange())
			data := captureStderr(t, func() {
				tc.calls(t, cm)
				for range 3 {
					if ok, _ := cm.Apply("c", "target", nil); ok != tc.applied {
						t.Errorf("Apply succeeded = %v, want %v", ok, tc.applied)
					}
				}
			})
			lines := strings.Split(strings.TrimSpace(data), "\n")
			if len(lines) != len(tc.want) {
				t.Fatalf("stderr has %d lines, want %d:\n%s", len(lines), len(tc.want), data)
			}
			for i, want := range tc.want {
				if !strings.HasPrefix(lines[i], "[WARN]") || !strings.Contains(lines[i], want) {
					t.Errorf("stderr line %d = %q, want a [WARN] line containing %q", i, lines[i], want)
				}
			}
		})
	}
}

// TestChangeManager_WarnsThroughRunLogger checks that once the run's logger
// is attached, a warning goes there and not to stderr: at Warn when the logger
// logs warnings, at Error when it does not, and nowhere when logging is off.
func TestChangeManager_WarnsThroughRunLogger(t *testing.T) {
	for _, tc := range []struct {
		name   string
		level  hclog.Level
		prefix string
	}{
		{"run logger at warn", hclog.Warn, "[WARN]"},
		{"run logger at the default error level", hclog.Error, "[ERROR]"},
		{"run logger off", hclog.Off, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			cm := &ChangeManager{logger: hclog.New(&hclog.LoggerOptions{Output: &buf, Level: tc.level})}
			cm.AddChange("c", pendingChange())
			stderr := captureStderr(t, func() {
				cm.Apply("c", "target", nil)
				cm.Apply("c", "target", nil)
			})
			if stderr != "" {
				t.Errorf("a manager with a run logger wrote to stderr:\n%s", stderr)
			}
			lines := strings.Count(buf.String(), "change refused")
			if tc.prefix == "" {
				if lines != 0 {
					t.Errorf("logging is off but the run log has %d lines:\n%s", lines, buf.String())
				}
				return
			}
			if lines != 1 || !strings.Contains(buf.String(), tc.prefix) {
				t.Errorf("run log has %d refusal lines, want 1 at %s:\n%s", lines, tc.prefix, buf.String())
			}
		})
	}
}

func TestChangeManager_AddChange(t *testing.T) {
	cm := &ChangeManager{}
	changeName := "test-change"
	change := pendingChange()

	cm.AddChange(changeName, change)

	if cm.Changes == nil {
		t.Error("Changes map should be initialized")
	}
	if _, exists := cm.Changes[changeName]; !exists {
		t.Error("Change should be added to the Changes map")
	}
}

func TestChangeManager_AddFunctions(t *testing.T) {
	change := noFuncsChange()
	if change.applyFunc != nil || change.revertFunc != nil {
		t.Error("Test is malformed: expected nil functions but got non-nil")
	}

	change.AddFunctions(goodApplyFunc, goodRevertFunc)
	if change.applyFunc == nil || change.revertFunc == nil {
		t.Error("Change functions should be updated")
	}
}

func TestChangeManager_Apply(t *testing.T) {
	tests := []struct {
		name            string
		allowed         bool
		changeName      string
		targetName      string
		changeInput     interface{}
		corrupted       bool
		expectedSuccess bool
	}{
		{
			name:            "Apply when allowed",
			allowed:         true,
			changeName:      "test-change",
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: true,
		},
		{
			name:            "Apply when not allowed",
			allowed:         false,
			changeName:      "test-change",
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: false,
		},
		{
			name:            "Apply when the target may be corrupted",
			allowed:         true,
			corrupted:       true,
			changeName:      "test-change",
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: false,
		},
		{
			name:            "Apply non-existent change",
			allowed:         true,
			changeName:      "non-existent",
			targetName:      "test-target",
			changeInput:     "test-input",
			expectedSuccess: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := &ChangeManager{
				permitted:      tt.allowed,
				CorruptedState: tt.corrupted,
				Changes: map[string]*Change{
					"test-change": {
						TargetName:  "test",
						Description: "test change",
						applyFunc:   goodApplyFunc,
						revertFunc:  goodRevertFunc,
					},
				},
			}

			success, _ := cm.Apply(tt.changeName, tt.targetName, tt.changeInput)
			if success != tt.expectedSuccess {
				t.Errorf("Apply() success = %v, expected %v", success, tt.expectedSuccess)
			}
		})
	}
}

func TestChangeManager_Revert(t *testing.T) {
	cm := &ChangeManager{
		Changes: map[string]*Change{
			"test-change": {
				TargetName:   "test",
				Description:  "test change",
				applyFunc:    goodApplyFunc,
				revertFunc:   goodRevertFunc,
				Applied:      true,
				TargetObject: "test-object",
			},
		},
	}

	cm.Revert("test-change")

	change := cm.Changes["test-change"]
	if !change.Reverted {
		t.Error("Change should be reverted")
	}
}

func TestChangeManager_RevertAll(t *testing.T) {
	t.Run("Revert All Changes", func(t *testing.T) {
		cm := &ChangeManager{
			Changes: map[string]*Change{
				"change1": {
					TargetName:   "target1",
					Description:  "change 1",
					applyFunc:    goodApplyFunc,
					revertFunc:   goodRevertFunc,
					Applied:      true,
					TargetObject: "object1",
				},
				"change2": {
					TargetName:   "target2",
					Description:  "change 2",
					applyFunc:    goodApplyFunc,
					revertFunc:   goodRevertFunc,
					Applied:      true,
					TargetObject: "object2",
				},
			},
		}

		cm.RevertAll()

		for name, change := range cm.Changes {
			if !change.Reverted {
				t.Errorf("Change %s should be reverted", name)
			}
		}
	})

	t.Run("Revert All With Bad Revert Function", func(t *testing.T) {
		cm := &ChangeManager{
			Changes: map[string]*Change{
				"bad-change": {
					TargetName:   "target",
					Description:  "bad change",
					applyFunc:    goodApplyFunc,
					revertFunc:   badRevertFunc,
					Applied:      true,
					TargetObject: "object",
				},
			},
		}

		cm.RevertAll()

		change := cm.Changes["bad-change"]
		if change.Reverted {
			t.Error("Change should not be reverted with bad revert function")
		}
		if !change.CorruptedState {
			t.Error("Change should be in corrupted state")
		}
		if !cm.CorruptedState {
			t.Error("ChangeManager should be in corrupted state")
		}
	})

	t.Run("Revert All Empty Changes", func(t *testing.T) {
		cm := &ChangeManager{
			Changes: map[string]*Change{},
		}

		// Should not panic
		cm.RevertAll()
	})
}

func TestChange_Precheck(t *testing.T) {
	t.Run("Valid Change", func(t *testing.T) {
		change := Change{
			TargetName:  "test-target",
			Description: "test description",
			applyFunc:   goodApplyFunc,
			revertFunc:  goodRevertFunc,
		}

		err := change.precheck()
		if err != nil {
			t.Errorf("Expected no error for valid change, got: %v", err)
		}
	})

	t.Run("Missing Apply Function", func(t *testing.T) {
		change := Change{
			TargetName:  "test-target",
			Description: "test description",
			revertFunc:  goodRevertFunc,
		}

		err := change.precheck()
		if err == nil {
			t.Error("Expected error for missing apply function")
		}
		if !strings.Contains(err.Error(), "applyFunc and revertFunc must be defined") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Missing Revert Function", func(t *testing.T) {
		change := Change{
			TargetName:  "test-target",
			Description: "test description",
			applyFunc:   goodApplyFunc,
		}

		err := change.precheck()
		if err == nil {
			t.Error("Expected error for missing revert function")
		}
		if !strings.Contains(err.Error(), "applyFunc and revertFunc must be defined") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Missing Target Name", func(t *testing.T) {
		change := Change{
			Description: "test description",
			applyFunc:   goodApplyFunc,
			revertFunc:  goodRevertFunc,
		}

		err := change.precheck()
		if err == nil {
			t.Error("Expected error for missing target name")
		}
		if !strings.Contains(err.Error(), "change must have a TargetName and Description defined") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Missing Description", func(t *testing.T) {
		change := Change{
			TargetName: "test-target",
			applyFunc:  goodApplyFunc,
			revertFunc: goodRevertFunc,
		}

		err := change.precheck()
		if err == nil {
			t.Error("Expected error for missing description")
		}
		if !strings.Contains(err.Error(), "change must have a TargetName and Description defined") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Change With Previous Error", func(t *testing.T) {
		change := Change{
			TargetName:  "test-target",
			Description: "test description",
			applyFunc:   goodApplyFunc,
			revertFunc:  goodRevertFunc,
			Error:       errors.New("previous error"),
		}

		err := change.precheck()
		if err == nil {
			t.Error("Expected error for change with previous error")
		}
		if !strings.Contains(err.Error(), "change has a previous error") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})
}

func TestChangeManager_RevertNonExistent(t *testing.T) {
	cm := &ChangeManager{
		Changes: map[string]*Change{},
	}

	// Should not panic when reverting non-existent change
	cm.Revert("non-existent-change")
}

func TestChange_RevertRunsOnce(t *testing.T) {
	reverts := 0
	cm := &ChangeManager{}
	change := Change{TargetName: "repo", Description: "enable branch protection"}
	change.AddFunctions(goodApplyFunc, func(any) error { reverts++; return nil })
	cm.AddChange("c", change)
	cm.permit()

	if ok, _ := cm.Apply("c", "repo", nil); !ok {
		t.Fatalf("Apply failed: %v", cm.Changes["c"].Error)
	}
	cm.RevertAll()
	cm.RevertAll()
	cm.Revert("c")
	if reverts != 1 {
		t.Errorf("revert ran %d times, want 1", reverts)
	}

	// Applying again after a revert makes the change revertible again.
	if ok, _ := cm.Apply("c", "repo", nil); !ok {
		t.Fatalf("second Apply failed: %v", cm.Changes["c"].Error)
	}
	cm.RevertAll()
	if reverts != 2 {
		t.Errorf("revert ran %d times after a second apply, want 2", reverts)
	}
}

func TestChange_ApplyTakesTargetName(t *testing.T) {
	cm := &ChangeManager{}
	change := Change{Description: "rotate key"}
	change.AddFunctions(goodApplyFunc, goodRevertFunc)
	cm.AddChange("rotate", change)
	cm.permit()

	if ok, _ := cm.Apply("rotate", "repo", nil); !ok {
		t.Fatalf("Apply with a target name failed: %v", cm.Changes["rotate"].Error)
	}
	if got := cm.Changes["rotate"].TargetName; got != "repo" {
		t.Errorf("TargetName = %q, want repo", got)
	}

	// With no target name anywhere, precheck still rejects the change.
	bare := Change{Description: "no target"}
	bare.AddFunctions(goodApplyFunc, goodRevertFunc)
	cm.AddChange("bare", bare)
	if ok, _ := cm.Apply("bare", "", nil); ok {
		t.Error("Apply succeeded with no target name")
	}
}

// orderedChanges returns a permitted change manager holding the named
// changes. Each change's revert appends its name to reverted, and fails while
// a change listed for it in builtOn, one that builds on it, is not reverted.
func orderedChanges(reverted *[]string, builtOn map[string][]string, names ...string) *ChangeManager {
	cm := &ChangeManager{}
	for _, name := range names {
		change := Change{TargetName: "repo", Description: name}
		change.AddFunctions(goodApplyFunc, func(any) error {
			for _, later := range builtOn[name] {
				if !slices.Contains(*reverted, later) {
					return errors.New(name + " was reverted while " + later + " still builds on it")
				}
			}
			*reverted = append(*reverted, name)
			return nil
		})
		cm.AddChange(name, change)
	}
	cm.permit()
	return cm
}

// RevertAll undoes the latest change first, so a change that builds on an
// earlier one is reverted before it. Map order is random, so this runs many
// times.
func TestChangeManager_RevertAllReversesApplyOrder(t *testing.T) {
	// The rule is set on the branch, and the label on the rule.
	builtOn := map[string][]string{"branch": {"rule"}, "rule": {"label"}}
	for i := range 50 {
		var reverted []string
		cm := orderedChanges(&reverted, builtOn, "label", "branch", "rule")
		for _, name := range []string{"branch", "rule", "label"} {
			if ok, _ := cm.Apply(name, "", nil); !ok {
				t.Fatalf("applying %s failed", name)
			}
		}
		cm.RevertAll()
		if got := strings.Join(reverted, ","); got != "label,rule,branch" {
			t.Fatalf("run %d: reverted %s, want label,rule,branch", i, got)
		}
		if cm.CorruptedState {
			t.Fatalf("run %d: reverting in order marked the target corrupted", i)
		}
	}
}

// A change reverted on its own and applied again is undone as the latest.
func TestChangeManager_RevertAllAfterReapply(t *testing.T) {
	var reverted []string
	cm := orderedChanges(&reverted, nil, "a", "b")
	cm.Apply("a", "", nil)
	cm.Apply("b", "", nil)
	cm.Revert("a")
	cm.Apply("a", "", nil)
	reverted = nil
	cm.RevertAll()
	if got := strings.Join(reverted, ","); got != "a,b" {
		t.Errorf("reverted %s, want a,b", got)
	}
	// Each change is undone once: a second RevertAll has nothing to do.
	reverted = nil
	cm.RevertAll()
	if len(reverted) != 0 {
		t.Errorf("a second RevertAll reverted %v", reverted)
	}
}

// A change marked applied without Apply is still reverted, after the ones
// Apply applied, in name order.
func TestChangeManager_RevertAllMarkedApplied(t *testing.T) {
	var reverted []string
	cm := orderedChanges(&reverted, nil, "z-applied", "b-marked", "a-marked")
	cm.Apply("z-applied", "", nil)
	cm.Changes["b-marked"].Applied = true
	cm.Changes["a-marked"].Applied = true
	cm.RevertAll()
	if got := strings.Join(reverted, ","); got != "z-applied,a-marked,b-marked" {
		t.Errorf("reverted %s, want z-applied,a-marked,b-marked", got)
	}
}
