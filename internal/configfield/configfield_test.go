package configfield

import "testing"

// Config pins a version with the version key only. A pin in the plugin field is
// rejected with an error that names the field and the fix, rather than resolved
// or looked up as a manifest name containing "@<version>".
func TestValidatePlugin(t *testing.T) {
	tests := []struct {
		name    string
		plugin  string
		wantErr string
	}{
		{name: "bare name", plugin: "acme/scanner"},
		{name: "local plugin", plugin: "local/scanner"},
		{name: "pinned", plugin: "acme/scanner@1.2.0", wantErr: `plugin "acme/scanner@1.2.0": put the version in version: 1.2.0`},
		{name: "v-prefixed pin", plugin: "acme/scanner@v1.2.0", wantErr: `plugin "acme/scanner@v1.2.0": put the version in version: 1.2.0`},
		{name: "spaces around the pin", plugin: "acme/scanner@ 1.2.0 ", wantErr: `plugin "acme/scanner@ 1.2.0 ": put the version in version: 1.2.0`},
		{name: "non-semver version", plugin: "acme/scanner@vnext", wantErr: `plugin "acme/scanner@vnext": put the version in version: vnext`},
		{name: "empty pin", plugin: "acme/scanner@", wantErr: `plugin "acme/scanner@": remove the trailing @; pin a version with version: <version>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePlugin(tt.plugin)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("ValidatePlugin(%q) = %v, want nil", tt.plugin, err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Errorf("ValidatePlugin(%q) = %v, want %q", tt.plugin, err, tt.wantErr)
			}
		})
	}
}
