package harness

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
)

type runOutputWriter struct {
	writeErr   error
	flushErr   error
	flushCalls int
}

func (w *runOutputWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *runOutputWriter) Flush() error {
	w.flushCalls++
	return w.flushErr
}

// The target announcement is flushed before plugin execution. If it cannot
// reach the caller, Run must report the output failure and start no plugin.
func TestRun_OutputFailureStopsBeforePlugins(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writeErr error
		flushErr error
	}{
		{name: "announcement write", writeErr: errors.New("run announcement write failed")},
		{name: "announcement flush", flushErr: errors.New("run announcement flush failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set("target", "svc")
			viper.Set("autoinstall", false)

			w := &runOutputWriter{writeErr: tc.writeErr, flushErr: tc.flushErr}
			var log bytes.Buffer
			logger := hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})
			called := false
			getPlugins := func() []*PluginPkg {
				called = true
				return nil
			}

			code := Run(context.Background(), w, logger, getPlugins)
			if code != InternalError {
				t.Errorf("Run = %d, want InternalError (%d)", code, InternalError)
			}
			if called {
				t.Error("Run called getPlugins after output failed")
			}
			if w.flushCalls != 1 {
				t.Errorf("Flush called %d times, want once", w.flushCalls)
			}
			wantErr := tc.writeErr
			if wantErr == nil {
				wantErr = tc.flushErr
			}
			if !strings.Contains(log.String(), wantErr.Error()) {
				t.Errorf("log %q does not report output failure %q", log.String(), wantErr)
			}
		})
	}
}
