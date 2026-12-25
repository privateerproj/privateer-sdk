package command

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

type installFlushErrorWriter struct {
	bytes.Buffer
	err     error
	flushed bool
}

func (w *installFlushErrorWriter) Flush() error {
	w.flushed = true
	return w.err
}

func TestInstallCmdReportsFlushError(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)
	viper.SetConfigFile(filepath.Join(t.TempDir(), "config.yml"))
	viper.Set("binaries-path", t.TempDir())

	flushErr := errors.New("output unavailable")
	w := &installFlushErrorWriter{err: flushErr}
	cmd := GetInstallCmd(func() Writer { return w }) //nolint:staticcheck // exercise the command used by the harness
	cmd.SetArgs([]string{"--from-config"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if !w.flushed {
		t.Error("install did not flush its output")
	}
	if !errors.Is(err, flushErr) || ExitCode(err) != InternalError {
		t.Errorf("Execute() error = %v (exit %d), want flush error with InternalError", err, ExitCode(err))
	}
}

func TestInstallCmdPreservesConfigErrorWhenFlushFails(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("config parse failed")
	configload.Record(loadErr)

	flushErr := errors.New("output unavailable")
	w := &installFlushErrorWriter{err: flushErr}
	cmd := GetInstallCmd(func() Writer { return w }) //nolint:staticcheck // exercise the command used by the harness
	cmd.SetArgs([]string{"--from-config"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if !w.flushed {
		t.Error("install did not attempt to flush after the config error")
	}
	if !errors.Is(err, loadErr) || errors.Is(err, flushErr) || ExitCode(err) != BadUsage {
		t.Errorf("Execute() error = %v (exit %d), want original config cause and BadUsage", err, ExitCode(err))
	}
}

func TestInstallCmdSuccessfulFlushReturnsNil(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	viper.Set("services", map[string]interface{}{
		"svc": map[string]interface{}{"plugin": "acme/ready", "version": "1.0.0"},
	})
	manifest := `{"plugins":{"acme/ready@1.0.0":{"name":"acme/ready","version":"1.0.0","binaryPath":"ready"}}}`
	if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &installFlushErrorWriter{}
	cmd := GetInstallCmd(func() Writer { return w }) //nolint:staticcheck // exercise the command used by the harness
	cmd.SetArgs([]string{"--from-config"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	if err := cmd.Execute(); err != nil {
		t.Errorf("successful install work and flush returned %v, want nil", err)
	}
	if !w.flushed {
		t.Error("install did not attempt to flush after successful work")
	}
}

// install --from-config must exit BadUsage, not succeed, when no config file
// was loaded and no services are configured.
func TestInstallCmdFromConfigNoConfigFileIsBadUsage(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	cmd := GetInstallCmd(func() Writer { return tabwriter.NewWriter(&bytes.Buffer{}, 0, 0, 1, ' ', 0) }) //nolint:staticcheck // the legacy command is the one under test
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--from-config"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("install --from-config succeeded with no config file")
	}
	var coded *ExitCodeError
	if !errors.As(err, &coded) || coded.Code != BadUsage {
		t.Fatalf("install --from-config error = %v (exit %d), want a BadUsage (%d) exit code", err, ExitCode(err), BadUsage)
	}
}

// install --from-config must exit BadUsage, not TestFail, when the active
// config did not load: pvtr run reports the same condition as a usage error,
// and a script should be able to tell a broken config from a failed install.
func TestInstallCmdFromConfigUnreadableIsBadUsage(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(errors.New("parse error"))

	cmd := GetInstallCmd(func() Writer { return tabwriter.NewWriter(&bytes.Buffer{}, 0, 0, 1, ' ', 0) }) //nolint:staticcheck // the legacy command is the one under test
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--from-config"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("install --from-config accepted a config that did not load")
	}
	var coded *ExitCodeError
	if !errors.As(err, &coded) || coded.Code != BadUsage {
		t.Fatalf("install --from-config error = %v (exit %d), want a BadUsage (%d) exit code", err, ExitCode(err), BadUsage)
	}
}
