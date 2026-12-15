package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// The trace log is written to disk, and is what people attach to a bug report
// or keep as a CI artifact, so no credential in the vars may reach it.
func TestNewConfig_TraceLogHoldsNoCredentials(t *testing.T) {
	for format, document := range map[string]string{
		"yaml": `
vars:
  private_key: LEAK-yaml-1
  github_pat: LEAK-yaml-2
  adoPat: LEAK-yaml-5
  smtpPass: LEAK-yaml-6
  repo_url: https://bot:LEAK-yaml-3@example.com/r.git
  accounts:
    - {user: visible-user, passwd: LEAK-yaml-4}
`,
		"toml": `
[vars]
signing_key = "LEAK-toml-1"
[[vars.accounts]]
user = "visible-user"
password = "LEAK-toml-2"
`,
		"json": `{"vars":{"session_cookie":"LEAK-json-1","accounts":[{"user":"visible-user","credentials":"LEAK-json-2"}]}}`,
	} {
		t.Run(format, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.SetConfigType(format)
			if err := viper.ReadConfig(strings.NewReader(document)); err != nil {
				t.Fatal(err)
			}
			// Only a named target logs to a file.
			viper.Set("service", "repo")
			dir := t.TempDir()
			viper.Set("write-directory", dir)
			viper.Set("write", true)
			viper.Set("loglevel", "trace")

			NewConfig(nil)

			var logged strings.Builder
			err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				data, err := os.ReadFile(path)
				logged.Write(data)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(logged.String(), "visible-user") {
				t.Fatalf("the vars were not logged, so the test proves nothing:\n%s", logged.String())
			}
			if strings.Contains(logged.String(), "LEAK-") {
				t.Errorf("a credential reached the log:\n%s", logged.String())
			}
		})
	}
}
