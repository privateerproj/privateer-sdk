package pluginkit

import (
	"errors"
	"slices"
	"testing"
)

// A plugin edits an applied change by copying it and adding the copy back. The
// copy is the same application to the target, so it is reverted once, as the
// entry now in Changes.
func TestChangeManager_ARecopiedChangeRevertsOnce(t *testing.T) {
	for name, revert := range map[string]func(*ChangeManager){
		"RevertAll": (*ChangeManager).RevertAll,
		"Revert":    func(cm *ChangeManager) { cm.Revert("c") },
	} {
		for label, key := range map[string]string{"same name": "c", "another name too": "d"} {
			if name == "Revert" && key == "d" {
				continue // Revert("c") does not reach the copy under "d".
			}
			t.Run(name+", "+label, func(t *testing.T) {
				var log []string
				cm := &ChangeManager{}
				cm.permit()
				applyNamed(t, cm, "c", recordingChange("first", &log, nil))
				edited := *cm.Changes["c"]
				edited.Description = "edited"
				cm.AddChange(key, edited)

				revert(cm)
				cm.RevertAll()

				if want := []string{"apply first", "revert first"}; !slices.Equal(log, want) {
					t.Errorf("got %v, want %v", log, want)
				}
				if !cm.Changes[key].Reverted || cm.CorruptedState {
					t.Errorf("reverted = %t, corrupted = %t", cm.Changes[key].Reverted, cm.CorruptedState)
				}
			})
		}
	}
}

// What the plugin changed on the copy is what gets reverted, as before the
// manager kept the original.
func TestChangeManager_ARecopiedChangeRevertsItsOwnObject(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", recordingChange("first", &log, nil))
	edited := *cm.Changes["c"]
	edited.TargetObject = "edited"
	cm.AddChange("c", edited)

	cm.RevertAll()

	if want := []string{"apply first", "revert edited"}; !slices.Equal(log, want) {
		t.Errorf("got %v, want %v", log, want)
	}
}

// A failed revert is not tried again through a copy.
func TestChangeManager_ARecopiedChangeIsNotRetried(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", recordingChange("first", &log, errors.New("stuck")))
	edited := *cm.Changes["c"]
	cm.AddChange("d", edited)

	cm.RevertAll()

	if want := []string{"apply first", "revert first"}; !slices.Equal(log, want) || !cm.CorruptedState {
		t.Errorf("got %v, corrupted = %t", log, cm.CorruptedState)
	}
}

// Applying a copy again after it was reverted is a new application, which is
// reverted like any other.
func TestChangeManager_ARecopiedChangeCanBeAppliedAgain(t *testing.T) {
	var log []string
	cm := &ChangeManager{}
	cm.permit()
	applyNamed(t, cm, "c", recordingChange("first", &log, nil))
	edited := *cm.Changes["c"]
	cm.AddChange("c", edited)
	cm.Revert("c")
	if ok, _ := cm.Apply("c", "target", nil); !ok {
		t.Fatal("Apply after Revert failed")
	}

	cm.RevertAll()

	want := []string{"apply first", "revert first", "apply first", "revert first"}
	if !slices.Equal(log, want) {
		t.Errorf("got %v, want %v", log, want)
	}
}
