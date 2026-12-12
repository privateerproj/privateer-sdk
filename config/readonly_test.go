package config

import (
	"testing"

	"github.com/spf13/viper"
)

func TestNewConfig_ReadOnlyOverridesInvasive(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		viper.Reset()
		t.Cleanup(viper.Reset)
		viper.Set("write", false)
		viper.Set("invasive", true)
		viper.Set("read-only", readOnly)

		c := NewConfig(nil)

		if c.ReadOnly != readOnly || c.Invasive == readOnly {
			t.Errorf("read-only %t: got ReadOnly %t, Invasive %t", readOnly, c.ReadOnly, c.Invasive)
		}
	}
}
