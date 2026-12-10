package command

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// pvtr update --prune trusts what ReadConfig records, so these go through
// ReadConfig itself rather than setting viper up by hand.
func TestReadConfig_RecordsTheLoadError(t *testing.T) {
	const toml = "[targets.a]\nplugin = \"acme/scanner\"\n"
	for _, tc := range []struct {
		name     string
		file     string // written to the working directory when set
		content  string
		explicit bool // pass file as --config
		wantErr  bool
	}{
		{name: "no config"},
		{name: "valid", file: "config.yml", content: "targets: {}\n"},
		{name: "malformed", file: "config.yml", content: "targets: [\n", wantErr: true},
		{name: "missing --config", file: "missing.yml", explicit: true, wantErr: true},
		// The search finds config.toml but parses it as YAML.
		{name: "found by search, not YAML", file: "config.toml", content: toml, wantErr: true},
		{name: "explicit TOML", file: "pvtr.toml", content: toml, explicit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Cleanup(func() { configload.Record(nil) })
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("PVTR_CONFIG", "")
			dir := t.TempDir()
			t.Chdir(dir)
			if tc.content != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}
			if tc.explicit {
				viper.Set("config", filepath.Join(dir, tc.file))
			}
			// A stale error must be replaced, not kept.
			configload.Record(os.ErrInvalid)

			ReadConfig()

			if err := configload.Err(); (err != nil) != tc.wantErr {
				t.Errorf("recorded %v, want an error: %t", err, tc.wantErr)
			}
		})
	}
}
