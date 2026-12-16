package harness

import (
	"bytes"
	"errors"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// bufWriter is a minimal command.Writer for tests.
type bufWriter struct{ bytes.Buffer }

func (b *bufWriter) Flush() error { return nil }

func TestGetPublishCmd_Flags(t *testing.T) {
	cmd := GetPublishCmd(func() Writer { return &bufWriter{} })
	if cmd.Use != "publish" {
		t.Errorf("Use = %q", cmd.Use)
	}
	// The producer-facing flags that survive: dist, registry, no-sync.
	for _, f := range []string{"dist", "registry", "no-sync"} {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("missing --%s flag", f)
		}
	}
	// The flags whose data now comes from the plugin manifest must be GONE.
	for _, f := range []string{"coordinate", "plugin", "evaluates", "plain-http"} {
		if cmd.Flags().Lookup(f) != nil {
			t.Errorf("--%s should have been removed (data comes from the plugin manifest)", f)
		}
	}
}

// A config that failed to load would fall back to the public hub, so publish
// refuses it before reading the dist directory or contacting anything.
func TestGetPublishCmd_RefusesAConfigThatDidNotLoad(t *testing.T) {
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	cmd := GetPublishCmd(func() Writer { return &bufWriter{} })
	cmd.SetArgs([]string{"--dist", t.TempDir()})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); !errors.Is(err, loadErr) {
		t.Fatalf("expected the config load error, got: %v", err)
	}
}
