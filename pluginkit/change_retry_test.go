package pluginkit

import (
	"errors"
	"testing"
)

// A plugin that fixes what stopped a revert clears Error and reverts again.
func TestChangeManager_AFailedRevertCanBeRetried(t *testing.T) {
	attempts := 0
	change := Change{TargetName: "target", Description: "flaky"}
	change.AddFunctions(
		func(any) (any, error) { return nil, nil },
		func(any) error {
			attempts++
			if attempts == 1 {
				return errors.New("unreachable")
			}
			return nil
		},
	)
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", change)

	cm.Revert("c")
	if !cm.CorruptedState || cm.Changes["c"].Reverted {
		t.Fatalf("after a failed revert: corrupted=%t reverted=%t", cm.CorruptedState, cm.Changes["c"].Reverted)
	}

	// Without clearing Error nothing is tried again.
	cm.Revert("c")
	if attempts != 1 {
		t.Fatalf("revertFunc ran %d times with Error still set", attempts)
	}

	cm.Changes["c"].Error = nil
	cm.Revert("c")

	if attempts != 2 || !cm.Changes["c"].Reverted {
		t.Errorf("attempts=%d reverted=%t, want a second attempt that succeeds", attempts, cm.Changes["c"].Reverted)
	}
	// The run has already been told the target may be modified.
	if !cm.CorruptedState {
		t.Error("a later success must not clear CorruptedState")
	}
}
