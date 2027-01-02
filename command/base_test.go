package command

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
)

func resetViper() {
	viper.Reset()
	configload.Record(nil)
}

// resolvedPath returns the symlink-resolved absolute path.
// On macOS, /var is a symlink to /private/var, so viper may
// return a resolved path that differs from os.MkdirTemp output.
func resolvedPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("failed to resolve path %q: %v", path, err)
	}
	return resolved
}

func TestSetBase_ConfigFlagDefaultIsEmpty(t *testing.T) {
	resetViper()
	cmd := &cobra.Command{Use: "test"}
	SetBase(cmd)

	flag := cmd.PersistentFlags().Lookup("config")
	if flag == nil {
		t.Fatal("expected config flag to be registered")
	} else if flag.DefValue != "" {
		t.Errorf("expected config flag default to be empty, got %q", flag.DefValue)
	}
}

func TestSetRunFlags_TargetAliasForService(t *testing.T) {
	resetViper()
	t.Cleanup(func() {
		viper.Reset()
		config.BindTargetFlags(nil)
	})
	cmd := &cobra.Command{Use: "test"}
	SetRunFlags(cmd)

	target := cmd.PersistentFlags().Lookup("target")
	if target == nil {
		t.Fatal("expected target flag to be registered")
	}
	if target.Shorthand != "" {
		t.Errorf("target flag shorthand: got = %q, want none (-t belongs to --test-suites)", target.Shorthand)
	}

	service := cmd.PersistentFlags().Lookup("service")
	if service == nil {
		t.Fatal("expected service flag to remain registered")
	} else if service.Shorthand != "s" {
		t.Errorf("service flag shorthand: got = %q, want = %q", service.Shorthand, "s")
	}

	if err := cmd.PersistentFlags().Set("target", "my-target"); err != nil {
		t.Fatalf("failed to set target flag: %v", err)
	}
	if got := viper.GetString("target"); got != "my-target" {
		t.Errorf("viper target binding: got = %q, want = %q", got, "my-target")
	}
}

// The harness launches each plugin subprocess with --service=<name> while the
// child inherits the parent's environment. An inherited PVTR_TARGET must not
// beat the explicitly passed flag, or every plugin in a multi-target run would
// resolve the same target and overwrite its results.
func TestSetRunFlags_ServiceFlagBeatsInheritedEnvTarget(t *testing.T) {
	resetViper()
	t.Cleanup(func() {
		viper.Reset()
		config.BindTargetFlags(nil)
	})
	viper.SetEnvPrefix("PVTR")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()

	cmd := &cobra.Command{Use: "test"}
	SetRunFlags(cmd)
	t.Setenv("PVTR_TARGET", "env-target")
	if err := cmd.PersistentFlags().Set("service", "flag-service"); err != nil {
		t.Fatal(err)
	}
	if got := config.TargetName(); got != "flag-service" {
		t.Errorf("config.TargetName() = %q, want = %q", got, "flag-service")
	}
}

func TestReadConfig_ExplicitConfigPath(t *testing.T) {
	resetViper()

	tmpDir, err := os.MkdirTemp("", "privateer-sdk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	configFile := filepath.Join(tmpDir, "custom.yml")
	if err := os.WriteFile(configFile, []byte("loglevel: debug\n"), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	viper.Set("config", configFile)
	ReadConfig()

	if resolvedPath(t, viper.ConfigFileUsed()) != resolvedPath(t, configFile) {
		t.Errorf("expected config file %q, got %q", resolvedPath(t, configFile), resolvedPath(t, viper.ConfigFileUsed()))
	}
	if viper.GetString("loglevel") != "debug" {
		t.Errorf("expected loglevel 'debug', got %q", viper.GetString("loglevel"))
	}
}

func TestReadConfig_SearchesCwd(t *testing.T) {
	resetViper()

	tmpDir, err := os.MkdirTemp("", "privateer-sdk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	configFile := filepath.Join(tmpDir, "config.yml")
	if err := os.WriteFile(configFile, []byte("loglevel: trace\n"), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}

	ReadConfig()

	if resolvedPath(t, viper.ConfigFileUsed()) != resolvedPath(t, configFile) {
		t.Errorf("expected config file %q, got %q", resolvedPath(t, configFile), resolvedPath(t, viper.ConfigFileUsed()))
	}
	if viper.GetString("loglevel") != "trace" {
		t.Errorf("expected loglevel 'trace', got %q", viper.GetString("loglevel"))
	}
}

func TestReadConfig_SearchesHomeDotPrivateer(t *testing.T) {
	resetViper()

	tmpDir, err := os.MkdirTemp("", "privateer-sdk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// Create ~/.privateer equivalent with config
	privateerDir := filepath.Join(tmpDir, ".privateer")
	if err := os.MkdirAll(privateerDir, 0755); err != nil {
		t.Fatalf("failed to create .privateer dir: %v", err)
	}
	configFile := filepath.Join(privateerDir, "config.yml")
	if err := os.WriteFile(configFile, []byte("loglevel: info\n"), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	// Override the home directory so UserHomeDir returns our tmpDir.
	// UserHomeDir reads HOME on Unix but USERPROFILE on Windows, so set
	// whichever applies to this platform. t.Setenv restores it automatically.
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", tmpDir)
	} else {
		t.Setenv("HOME", tmpDir)
	}

	// Chdir to a dir with no config.yml so cwd search misses
	emptyDir, err := os.MkdirTemp("", "privateer-sdk-empty-*")
	if err != nil {
		t.Fatalf("failed to create empty dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(emptyDir) }()

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if err := os.Chdir(emptyDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}

	ReadConfig()

	if resolvedPath(t, viper.ConfigFileUsed()) != resolvedPath(t, configFile) {
		t.Errorf("expected config file %q, got %q", resolvedPath(t, configFile), resolvedPath(t, viper.ConfigFileUsed()))
	}
	if viper.GetString("loglevel") != "info" {
		t.Errorf("expected loglevel 'info', got %q", viper.GetString("loglevel"))
	}
}

// The working-directory config wins over the home config for every key except
// the restricted ones (binaries-path, hub-url, require-signed-plugins), which
// come from the home config. base_workdir_test.go covers those in full.
func TestReadConfig_CwdTakesPrecedenceOverHomeForUnrestrictedKeys(t *testing.T) {
	resetViper()

	tmpDir, err := os.MkdirTemp("", "privateer-sdk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// Create ~/.privateer config
	privateerDir := filepath.Join(tmpDir, ".privateer")
	if err := os.MkdirAll(privateerDir, 0755); err != nil {
		t.Fatalf("failed to create .privateer dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(privateerDir, "config.yml"), []byte("loglevel: warn\nhub-url: https://hub.home.test\n"), 0644); err != nil {
		t.Fatalf("failed to write home config: %v", err)
	}

	// Create cwd config
	cwdDir, err := os.MkdirTemp("", "privateer-sdk-cwd-*")
	if err != nil {
		t.Fatalf("failed to create cwd dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(cwdDir) }()

	cwdConfig := filepath.Join(cwdDir, "config.yml")
	if err := os.WriteFile(cwdConfig, []byte("loglevel: debug\nhub-url: https://hub.cwd.test\n"), 0644); err != nil {
		t.Fatalf("failed to write cwd config: %v", err)
	}

	// Override the home directory (USERPROFILE on Windows, HOME elsewhere)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", tmpDir)
	} else {
		t.Setenv("HOME", tmpDir)
	}

	// Chdir to cwd with config
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if err := os.Chdir(cwdDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}

	ReadConfig()

	if resolvedPath(t, viper.ConfigFileUsed()) != resolvedPath(t, cwdConfig) {
		t.Errorf("expected cwd config %q to take precedence, got %q", resolvedPath(t, cwdConfig), resolvedPath(t, viper.ConfigFileUsed()))
	}
	if viper.GetString("loglevel") != "debug" {
		t.Errorf("expected loglevel 'debug' from cwd config, got %q", viper.GetString("loglevel"))
	}
	if got := viper.GetString("hub-url"); got != "https://hub.home.test" {
		t.Errorf("expected hub-url from home config, got %q", got)
	}
}

func TestReadConfig_UnprefixedEnvIgnored(t *testing.T) {
	resetViper()
	t.Setenv("LOGLEVEL", "trace")
	ReadConfig()
	if viper.GetString("loglevel") == "trace" {
		t.Error("unprefixed env var should not override config")
	}
}

func TestReadConfig_PrefixedEnvOverrides(t *testing.T) {
	resetViper()
	t.Setenv("PVTR_LOGLEVEL", "debug")
	ReadConfig()
	if viper.GetString("loglevel") != "debug" {
		t.Errorf("expected 'debug', got %q", viper.GetString("loglevel"))
	}
}

func TestReadConfig_HyphenatedKeyViaUnderscoredEnv(t *testing.T) {
	resetViper()
	t.Setenv("PVTR_WRITE_DIRECTORY", "/tmp/test-output")
	ReadConfig()
	if viper.GetString("write-directory") != "/tmp/test-output" {
		t.Errorf("expected '/tmp/test-output', got %q", viper.GetString("write-directory"))
	}
}

func TestReadConfig_MissingDefaultConfigDoesNotLogError(t *testing.T) {
	resetViper()
	emptyDir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()
	if err := os.Chdir(emptyDir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", emptyDir)
	t.Setenv("USERPROFILE", emptyDir)

	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origWriter)

	ReadConfig()

	if logBuf.Len() > 0 {
		t.Errorf("expected no log output when default config is missing, got: %s", logBuf.String())
	}
}

func TestReadConfig_ExplicitMissingConfigLogsError(t *testing.T) {
	resetViper()
	t.Cleanup(resetViper)
	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origWriter)

	viper.Set("config", filepath.Join(t.TempDir(), "nonexistent.yml"))
	ReadConfig()

	if !strings.Contains(logBuf.String(), "[ERROR]") {
		t.Errorf("expected [ERROR] in log output for explicit missing config, got: %s", logBuf.String())
	}
}

// --test-suites and --silent are accepted but read by nothing, so a run says
// so when one is used, and help leaves them out.
func TestSetRunFlags_DeprecatesFlagsWithNoEffect(t *testing.T) {
	for _, tc := range []struct {
		name, arg, replacement string
	}{
		{name: "test-suites", arg: "-t", replacement: "use --target"},
		{name: "test-suites", arg: "--test-suites", replacement: "use --target"},
		{name: "silent", arg: "--silent", replacement: "use --loglevel"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			resetViper()
			t.Cleanup(func() {
				viper.Reset()
				config.BindTargetFlags(nil)
			})
			ran := false
			cmd := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) { ran = true }}
			SetRunFlags(cmd)

			flag := cmd.PersistentFlags().Lookup(tc.name)
			if flag == nil {
				t.Fatalf("expected --%s to stay registered, so existing scripts keep working", tc.name)
			}
			if !strings.Contains(flag.Deprecated, tc.replacement) {
				t.Errorf("--%s deprecation = %q, want it to say %q", tc.name, flag.Deprecated, tc.replacement)
			}

			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			args := []string{tc.arg}
			if tc.name == "test-suites" {
				args = append(args, "my-target")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("run with %s: %v", tc.arg, err)
			}
			if !ran {
				t.Errorf("run with %s did not run", tc.arg)
			}
			want := "Flag --" + tc.name + " has been deprecated, " + flag.Deprecated
			if !strings.Contains(errOut.String()+out.String(), want) {
				t.Errorf("run with %s printed out=%q err=%q, want the warning %q", tc.arg, out.String(), errOut.String(), want)
			}

			if usage := cmd.UsageString(); strings.Contains(usage, "--"+tc.name) {
				t.Errorf("help still lists --%s:\n%s", tc.name, usage)
			}
		})
	}
}
