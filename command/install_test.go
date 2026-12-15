package command

import (
	"bytes"
	"errors"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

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
