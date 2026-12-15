package install

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// configureServices sets the viper state missingFromConfig reads: an empty
// binaries dir (so no plugin is installed) and two services requesting
// different plugins, one version-pinned. It resets viper afterwards so tests
// don't leak.
func configureServices(t *testing.T) {
	t.Helper()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"svc-a": map[string]interface{}{"plugin": "acme/alpha"},
		"svc-b": map[string]interface{}{"plugin": "acme/beta", "version": "1.2.0"},
	})
}

// Config pins a version with the version key only. A pin in the plugin field
// is refused before anything is installed, and a targeted run checks only the
// named service, so an unrelated broken entry does not block it.
func TestMissingFromConfig_RejectsVersionPinInPluginField(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	viper.Set("services", map[string]interface{}{
		"good": map[string]interface{}{"plugin": "acme/alpha"},
		"bad":  map[string]interface{}{"plugin": "acme/beta@1.2.0"},
	})

	_, err := missingFromConfig("")
	want := `plugin "acme/beta@1.2.0": put the version in version: 1.2.0`
	if err == nil || err.Error() != want {
		t.Errorf("missingFromConfig(\"\") error = %v, want %q", err, want)
	}

	got, err := missingFromConfig("good")
	if err != nil {
		t.Fatalf("targeted lookup hit another service's invalid plugin field: %v", err)
	}
	if len(got) != 1 || got[0] != "acme/alpha" {
		t.Errorf("missingFromConfig(\"good\") = %v, want [acme/alpha]", got)
	}
}

// ReadConfig logs a config it cannot read and carries on. FromConfig must not
// then install nothing and report success.
func TestFromConfigRefusesAConfigThatDidNotLoad(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	err := FromConfig(context.Background(), io.Discard, "")
	if err == nil {
		t.Fatal("FromConfig accepted a config that did not load")
	}
	if !strings.Contains(err.Error(), "could not be read") || !strings.Contains(err.Error(), "parse error") {
		t.Errorf("error = %v, want it to name the read failure and its cause", err)
	}
	// Callers map the sentinel to a usage exit code; the recorded error stays
	// matchable for anyone who wants the cause.
	if !errors.Is(err, ErrConfigUnreadable) {
		t.Errorf("error = %v, want it to match ErrConfigUnreadable", err)
	}
	if !errors.Is(err, loadErr) {
		t.Errorf("error = %v, want it to match the recorded load error", err)
	}
}

// A missing config is not a failed one: with nothing recorded, FromConfig stays
// the no-op it was.
func TestFromConfigNoConfigIsANoOp(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	if err := FromConfig(context.Background(), io.Discard, ""); err != nil {
		t.Fatalf("FromConfig with no config = %v, want nil", err)
	}
}

func TestMissingFromConfig_TargetScoping(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   []string
	}{
		{"empty target resolves every service", "", []string{"acme/alpha", "acme/beta@1.2.0"}},
		{"target scopes to the named service", "svc-a", []string{"acme/alpha"}},
		{"target scopes to a version-pinned service", "svc-b", []string{"acme/beta@1.2.0"}},
		{"mixed-case target matches the lowercased service key", "Svc-A", []string{"acme/alpha"}},
		{"unknown target resolves nothing", "ghost", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configureServices(t)
			got, err := missingFromConfig(tt.target)
			if err != nil {
				t.Fatalf("missingFromConfig(%q) error = %v", tt.target, err)
			}
			// Service map iteration order is nondeterministic; compare sorted.
			sort.Strings(got)
			if len(got) != len(tt.want) {
				t.Fatalf("missingFromConfig(%q) = %v, want %v", tt.target, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("missingFromConfig(%q)[%d] = %q, want %q", tt.target, i, got[i], tt.want[i])
				}
			}
		})
	}
}
