package pluginkit

import (
	"errors"
	"slices"
	"testing"
)

// recordingChange is a change that appends to log when it is applied and when
// it is reverted.
func recordingChange(label string, log *[]string, revertErr error) Change {
	change := Change{TargetName: "target", Description: label}
	change.AddFunctions(
		func(any) (any, error) {
			*log = append(*log, "apply "+label)
			return label, nil
		},
		func(data any) error {
			*log = append(*log, "revert "+data.(string))
			return revertErr
		},
	)
	return change
}

// applyNamed adds change under name and applies it.
func applyNamed(t *testing.T, cm *ChangeManager, name string, change Change) {
	t.Helper()
	cm.AddChange(name, change)
	if ok, _ := cm.Apply(name, "target", nil); !ok {
		t.Fatalf("Apply(%q) failed", name)
	}
}

// A step that registers its change each time it runs replaces the applied one.
// Both were applied to the target, so both must be undone, latest first, each
// with its own object.
func TestChangeManager_RevertsReplacedChanges(t *testing.T) {
	want := []string{"apply first", "apply second", "revert second", "revert first"}
	for name, revert := range map[string]func(*ChangeManager){
		"RevertAll": (*ChangeManager).RevertAll,
		"Revert":    func(cm *ChangeManager) { cm.Revert("c") },
	} {
		t.Run(name, func(t *testing.T) {
			var log []string
			cm := &ChangeManager{}
			cm.permit()
			applyNamed(t, cm, "c", recordingChange("first", &log, nil))
			applyNamed(t, cm, "c", recordingChange("second", &log, nil))

			revert(cm)

			if !slices.Equal(log, want) {
				t.Errorf("got %v, want %v", log, want)
			}
		})
	}
}

// The replacement may never be applied; the applied change is still undone.
func TestChangeManager_RevertsAChangeReplacedByAnUnapplied(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", recordingChange("first", &log, nil))
	cm.AddChange("c", recordingChange("second", &log, nil))

	cm.RevertAll()

	if want := []string{"apply first", "revert first"}; !slices.Equal(log, want) {
		t.Errorf("got %v, want %v", log, want)
	}
}

func TestChangeManager_ReplacedChangeThatFailsToRevertCorrupts(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", recordingChange("first", &log, errors.New("stuck")))
	applyNamed(t, cm, "c", recordingChange("second", &log, nil))

	cm.RevertAll()

	if !cm.CorruptedState {
		t.Error("a replaced change that cannot be reverted must mark the target corrupted")
	}
}

// Reverting one name leaves changes applied under other names alone.
func TestChangeManager_RevertLeavesOtherNames(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "a", recordingChange("a", &log, nil))
	applyNamed(t, cm, "b", recordingChange("b", &log, nil))

	cm.Revert("a")

	if want := []string{"apply a", "apply b", "revert a"}; !slices.Equal(log, want) {
		t.Errorf("got %v, want %v", log, want)
	}
}
