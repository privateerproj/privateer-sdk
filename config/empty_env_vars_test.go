package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// A CI job that passes an unset secret exports the variable with no value, so
// an empty env var must not count as a value for a var.
func TestNewConfig_EmptyEnvVarIsUnset(t *testing.T) {
	const missing = "missing required variables: [token]"

	tests := []struct {
		name    string
		key     string // "targets" or "services"
		token   string // token in the target's config vars, if any
		env     map[string]string
		want    string
		wantErr string
	}{
		{
			name:    "does not satisfy a required var",
			key:     "targets",
			env:     map[string]string{"PVTR_VARS_TOKEN": ""},
			wantErr: missing,
		},
		{
			name:  "global env var keeps the config value",
			key:   "targets",
			token: "from-config",
			env:   map[string]string{"PVTR_VARS_TOKEN": ""},
			want:  "from-config",
		},
		{
			name:  "target env var keeps the config value",
			key:   "targets",
			token: "from-config",
			env:   map[string]string{"PVTR_TARGETS_MY_TARGET_VARS_TOKEN": ""},
			want:  "from-config",
		},
		{
			name: "target env var falls back to the global one",
			key:  "targets",
			env: map[string]string{
				"PVTR_TARGETS_MY_TARGET_VARS_TOKEN": "",
				"PVTR_VARS_TOKEN":                   "from-global-env",
			},
			want: "from-global-env",
		},
		{
			name: "legacy services env var falls back to the global one",
			key:  "services",
			env: map[string]string{
				"PVTR_SERVICES_MY_TARGET_VARS_TOKEN": "",
				"PVTR_VARS_TOKEN":                    "from-global-env",
			},
			want: "from-global-env",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			cfgYAML := "write: false\n" + tt.key + `:
  my-target:
    policy:
      catalogs: [FINOS-CCC]
      applicability: [tlp_green]
`
			if tt.token != "" {
				cfgYAML += "    vars:\n      token: " + tt.token + "\n"
			}
			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(strings.NewReader(cfgYAML)); err != nil {
				t.Fatalf("error reading config: %v", err)
			}
			viper.Set("target", "my-target")

			cfg := NewConfig([]string{"token"})
			if tt.wantErr != "" {
				if cfg.Error == nil || !strings.Contains(cfg.Error.Error(), tt.wantErr) {
					t.Fatalf("Error = %v, want it to contain %q", cfg.Error, tt.wantErr)
				}
				return
			}
			if cfg.Error != nil {
				t.Fatalf("unexpected error: %v", cfg.Error)
			}
			if got := cfg.GetString("token"); got != tt.want {
				t.Errorf("token = %q, want %q", got, tt.want)
			}
		})
	}
}
