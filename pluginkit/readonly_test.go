package pluginkit

import (
	"slices"
	"testing"

	"github.com/spf13/viper"
)

func TestApply_ReadOnlyBlocksEveryWayOfPermitting(t *testing.T) {
	for name, permit := range map[string]func(*ChangeManager){
		"permitted by the SDK": func(cm *ChangeManager) { cm.permit() },
		"deprecated Allow":     func(cm *ChangeManager) { cm.Allowed = true },
		"not permitted":        func(*ChangeManager) {},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set("read-only", true)
			t.Cleanup(viper.Reset)
			applied := 0
			change := Change{TargetName: "bucket", Description: "make public"}
			change.AddFunctions(
				func(any) (any, error) { applied++; return nil, nil },
				func(any) error { return nil },
			)
			cm := &ChangeManager{}
			cm.AddChange("publish", change)
			permit(cm)

			if cm.Permitted() {
				t.Error("Permitted() = true on a read-only run")
			}
			for range 2 {
				if ok, _ := cm.Apply("publish", "bucket", nil); ok {
					t.Error("Apply succeeded on a read-only run")
				}
			}
			if applied != 0 {
				t.Errorf("the change ran %d times", applied)
			}
			if got := cm.Blocked(); !slices.Equal(got, []string{"publish"}) {
				t.Errorf("Blocked() = %v", got)
			}
		})
	}
}
