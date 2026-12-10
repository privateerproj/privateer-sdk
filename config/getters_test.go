package config

import (
	"bytes"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// withEnvAwareViper resets viper and configures it exactly as command.ReadConfig
// does (PVTR_ env prefix, AutomaticEnv, "-"→"_" key replacer), so a test can
// exercise the real PVTR_* env → viper path. It can't call command.ReadConfig
// directly: command imports config, so a config test importing command cycles.
func withEnvAwareViper(t *testing.T) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetEnvPrefix("PVTR")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()
}

var testConfig = Config{
	Vars: map[string]interface{}{
		"stringKey": "value1",
		"intKey":    123,
		"boolKey":   true,
		"map[string]interface {}Key": map[string]interface{}{
			"key1": "value1",
		},
		"[]stringKey": []string{"value1", "value2"},
		"[]intKey":    []int{1, 2},
	},
}

var testData = []struct {
	name     string
	expected interface{}
	typeStr  string
}{
	{
		name:     "existing string key",
		expected: testConfig.Vars["stringKey"],
		typeStr:  "string",
	},
	{
		name:     "existing int key",
		expected: testConfig.Vars["intKey"],
		typeStr:  "int",
	},
	{
		name:     "existing bool key",
		expected: testConfig.Vars["boolKey"],
		typeStr:  "bool",
	},
	{
		name:     "existing string slice key",
		expected: testConfig.Vars["[]stringeKey"],
		typeStr:  "[]string",
	},
	{
		name:     "existing int slice key",
		expected: testConfig.Vars["[]intKey"],
		typeStr:  "[]int",
	},
	{
		name:     "existing map key",
		expected: testConfig.Vars["map[string]interface {}Key"],
		typeStr:  "map[string]interface {}",
	},
	{
		name:     "missing key",
		expected: nil,
		typeStr:  "missing",
	},
}

func TestGetVar(t *testing.T) {

	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val, valType := testConfig.GetVar(tt.typeStr + "Key")

			// Leave the complex object validation for other tests
			if valType == "string" || valType == "int" || valType == "bool" {
				if val != tt.expected {
					t.Errorf("expected value %v, got %v", tt.expected, val)
				}
				if valType != tt.typeStr {
					t.Errorf("expected type %v, got %v", tt.typeStr, valType)
				}
			}
			if valType == "" {
				t.Errorf("expected a value type, got empty string")
			}
		})
	}
}

func TestGetString(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetString(tt.typeStr + "Key")

			if tt.typeStr == "string" {
				if val != tt.expected {
					t.Errorf("expected value %v, got %v", tt.expected, val)
				}
			} else {
				if val != "" {
					t.Errorf("expected empty string, got %v", val)
				}
			}
		})
	}
}

func TestGetInt(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetInt(tt.typeStr + "Key")

			if tt.typeStr == "int" {
				if val != tt.expected {
					t.Errorf("expected value %v, got %v", tt.expected, val)
				}
			} else {
				if val != 0 {
					t.Errorf("expected 0, got %v", val)
				}
			}
		})
	}
}

func TestGetBool(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetBool(tt.typeStr + "Key")

			if tt.typeStr == "bool" {
				if val != tt.expected {
					t.Errorf("expected value %v, got %v", tt.expected, val)
				}
			} else {
				if val != false {
					t.Errorf("expected false, got %v", val)
				}
			}
		})
	}
}

func TestGetMap(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetMap(tt.typeStr + "Key")

			if tt.typeStr == "map[string]interface {}" {
				for k, v := range val {
					if testConfig.Vars["map[string]interface {}Key"].(map[string]interface{})[k] != v {
						t.Errorf("expected value %v, got %v", testConfig.Vars["map[string]interface {}Key"].(map[string]interface{})[k], v)
					}
				}
			} else {
				if val != nil {
					t.Errorf("expected nil, got %v", val)
				}
			}
		})
	}
}

func TestGetStringSlice(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetStringSlice(tt.typeStr + "Key")

			if tt.typeStr == "[]string" {
				for i, v := range val {
					if testConfig.Vars["[]stringKey"].([]string)[i] != v {
						t.Errorf("expected value %v, got %v", testConfig.Vars["[]stringKey"].([]string)[i], v)
					}
				}
			} else {
				if val != nil {
					t.Errorf("expected nil, got %v", val)
				}
			}
		})
	}
}

func TestGetIntSlice(t *testing.T) {
	for _, tt := range testData {
		t.Run(tt.name, func(t *testing.T) {
			val := testConfig.GetIntSlice(tt.typeStr + "Key")

			if tt.typeStr == "[]int" {
				for i, v := range val {
					if testConfig.Vars["[]intKey"].([]int)[i] != v {
						t.Errorf("expected value %v, got %v", testConfig.Vars["[]intKey"].([]int)[i], v)
					}
				}
			} else {
				if val != nil {
					t.Errorf("expected nil, got %v", val)
				}
			}
		})
	}
}

func TestGetBinariesPath(t *testing.T) {
	orig := viper.GetString("binaries-path")
	defer viper.Set("binaries-path", orig)

	viper.Set("binaries-path", "/path/to/bin")
	if got := GetBinariesPath(); got != "/path/to/bin" {
		t.Errorf("GetBinariesPath() = %q, want /path/to/bin", got)
	}

	viper.Set("binaries-path", "")
	if got := GetBinariesPath(); !strings.HasSuffix(got, filepath.Join(".privateer", "bin")) {
		t.Errorf("GetBinariesPath() = %q, want the ~/.privateer/bin default", got)
	}
}

func TestAutoInstall(t *testing.T) {
	orig := viper.GetBool("autoinstall")
	defer viper.Set("autoinstall", orig)

	viper.Set("autoinstall", true)
	if !AutoInstall() {
		t.Error("AutoInstall() = false, want true")
	}

	viper.Set("autoinstall", false)
	if AutoInstall() {
		t.Error("AutoInstall() = true, want false")
	}
}

// The CI path: an operator enables autoinstall by exporting PVTR_AUTOINSTALL
// rather than editing config.yml. This must feed through viper's AutomaticEnv to
// AutoInstall(); viper.Set bypasses that binding, so it gets its own test.
func TestAutoInstall_FromEnv(t *testing.T) {
	withEnvAwareViper(t)
	t.Setenv("PVTR_AUTOINSTALL", "true")
	if !AutoInstall() {
		t.Error("AutoInstall() = false with PVTR_AUTOINSTALL=true, want true")
	}
}

func TestRequireSignedPlugins(t *testing.T) {
	withEnvAwareViper(t)
	if RequireSignedPlugins() {
		t.Error("RequireSignedPlugins() = true by default, want false")
	}
	viper.Set("require-signed-plugins", true)
	if !RequireSignedPlugins() {
		t.Error("RequireSignedPlugins() = false after viper.Set, want true")
	}
}

// CI enables enforcement by exporting PVTR_REQUIRE_SIGNED_PLUGINS.
func TestRequireSignedPlugins_FromEnv(t *testing.T) {
	withEnvAwareViper(t)
	t.Setenv("PVTR_REQUIRE_SIGNED_PLUGINS", "true")
	if !RequireSignedPlugins() {
		t.Error("RequireSignedPlugins() = false with PVTR_REQUIRE_SIGNED_PLUGINS=true, want true")
	}
}

func TestGetServiceVersion_NormalizesLeadingV(t *testing.T) {
	t.Cleanup(viper.Reset)
	cases := map[string]string{
		"v1.4.0": "1.4.0", // semver "v" stripped to match bare manifest/hub versions
		"1.4.0":  "1.4.0", // already bare, unchanged
		"":       "",      // unpinned, unchanged
		"vnext":  "vnext", // non-semver "v"-word left alone
	}
	for configured, want := range cases {
		viper.Set("services", map[string]interface{}{
			"svc": map[string]interface{}{"version": configured},
		})
		if got := GetServiceVersion("svc"); got != want {
			t.Errorf("GetServiceVersion() for %q = %q, want %q", configured, got, want)
		}
	}
}

func TestGetServices(t *testing.T) {
	orig := viper.GetStringMap("services")
	defer viper.Set("services", orig)

	viper.Set("services", map[string]interface{}{
		"svc1": map[string]interface{}{"plugin": "my-plugin"},
		"svc2": map[string]interface{}{"plugin": "other/plugin"},
	})
	got := GetServices()
	if len(got) != 2 {
		t.Errorf("GetServices() returned %d entries, want 2", len(got))
	}
	if _, ok := got["svc1"]; !ok {
		t.Error("GetServices() missing key svc1")
	}
	if _, ok := got["svc2"]; !ok {
		t.Error("GetServices() missing key svc2")
	}

	viper.Set("services", map[string]interface{}{})
	got = GetServices()
	if len(got) != 0 {
		t.Errorf("GetServices() returned %d entries, want 0", len(got))
	}
}

func TestGetServicePlugin(t *testing.T) {
	origServices := viper.GetStringMap("services")
	origPlugin := viper.GetString("services.svc1.plugin")
	defer func() {
		viper.Set("services", origServices)
		viper.Set("services.svc1.plugin", origPlugin)
	}()

	viper.Set("services", map[string]interface{}{
		"svc1": map[string]interface{}{"plugin": "ossf/pvtr-github-repo-scanner"},
	})
	if got := GetServicePlugin("svc1"); got != "ossf/pvtr-github-repo-scanner" {
		t.Errorf("GetServicePlugin(\"svc1\") = %q, want ossf/pvtr-github-repo-scanner", got)
	}
	if got := GetServicePlugin("nonexistent"); got != "" {
		t.Errorf("GetServicePlugin(\"nonexistent\") = %q, want empty", got)
	}
}

func TestTargetName(t *testing.T) {
	tests := []struct {
		name    string
		target  string
		service string
		want    string
	}{
		{name: "target only", target: "tgt-1", want: "tgt-1"},
		{name: "service only", service: "svc-1", want: "svc-1"},
		{name: "target wins over service", target: "tgt-1", service: "svc-1", want: "tgt-1"},
		{name: "neither set", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			if tt.target != "" {
				viper.Set("target", tt.target)
			}
			if tt.service != "" {
				viper.Set("service", tt.service)
			}
			if got := TargetName(); got != tt.want {
				t.Errorf("TargetName() = %q, want = %q", got, tt.want)
			}
		})
	}
}

// bindTestFlags registers a run-style flag set with the config package the way
// command.SetRunFlags does, so TargetName sees flag Changed state. Call AFTER
// any viper.Reset in the test, since Reset drops viper's flag bindings.
func bindTestFlags(t *testing.T) *pflag.FlagSet {
	t.Helper()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.StringP("service", "s", "", "")
	fs.String("target", "", "")
	_ = viper.BindPFlag("service", fs.Lookup("service"))
	_ = viper.BindPFlag("target", fs.Lookup("target"))
	BindTargetFlags(fs)
	t.Cleanup(func() { BindTargetFlags(nil) })
	return fs
}

func TestTargetName_ChangedTargetFlagBeatsServiceFlag(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	fs := bindTestFlags(t)
	if err := fs.Set("service", "flag-service"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("target", "flag-target"); err != nil {
		t.Fatal(err)
	}
	if got := TargetName(); got != "flag-target" {
		t.Errorf("TargetName() = %q, want = %q", got, "flag-target")
	}
}

func TestTargetName_ChangedServiceFlagBeatsEnvTarget(t *testing.T) {
	withEnvAwareViper(t)
	fs := bindTestFlags(t)
	t.Setenv("PVTR_TARGET", "env-target")
	if err := fs.Set("service", "flag-service"); err != nil {
		t.Fatal(err)
	}
	if got := TargetName(); got != "flag-service" {
		t.Errorf("TargetName() = %q, want = %q (explicit flag must beat inherited env)", got, "flag-service")
	}
}

func TestTargetName_ChangedServiceFlagBeatsConfigTarget(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(bytes.NewBufferString("target: config-target\n")); err != nil {
		t.Fatal(err)
	}
	fs := bindTestFlags(t)
	if err := fs.Set("service", "flag-service"); err != nil {
		t.Fatal(err)
	}
	if got := TargetName(); got != "flag-service" {
		t.Errorf("TargetName() = %q, want = %q (explicit flag must beat config file)", got, "flag-service")
	}
}

func TestTargetsKey_EnvTargetsDoesNotMaskServices(t *testing.T) {
	withEnvAwareViper(t)
	t.Setenv("PVTR_TARGETS", "oops")
	viper.Set("services", map[string]interface{}{
		"svc1": map[string]interface{}{"plugin": "my-plugin"},
	})
	if got := GetServicePlugin("svc1"); got != "my-plugin" {
		t.Errorf("GetServicePlugin(%q) = %q, want my-plugin (PVTR_TARGETS must not mask services)", "svc1", got)
	}
	if got := GetServices(); len(got) != 1 {
		t.Errorf("GetServices() returned %d entries, want 1", len(got))
	}
}

func TestTargetsKey_EmptyTargetsMapFallsBackToServices(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
targets: {}
services:
  svc1:
    plugin: my-plugin
`))
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	if got := GetServicePlugin("svc1"); got != "my-plugin" {
		t.Errorf("GetServicePlugin(%q) = %q, want my-plugin (empty targets map must not mask services)", "svc1", got)
	}
}

func TestTargetName_FromEnv(t *testing.T) {
	withEnvAwareViper(t)
	t.Setenv("PVTR_TARGET", "env-target")
	if got := TargetName(); got != "env-target" {
		t.Errorf("TargetName() = %q, want = %q", got, "env-target")
	}
}

func TestGetServices_TargetsAlias(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("targets", map[string]interface{}{
		"tgt1": map[string]interface{}{"plugin": "my-plugin"},
	})
	got := GetServices()
	if len(got) != 1 {
		t.Fatalf("GetServices() returned %d entries, want 1", len(got))
	}
	if _, ok := got["tgt1"]; !ok {
		t.Error("GetServices() missing key tgt1")
	}
}

func TestGetServices_TargetsWinsOverServices(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("services", map[string]interface{}{
		"svc1": map[string]interface{}{"plugin": "legacy-plugin"},
	})
	viper.Set("targets", map[string]interface{}{
		"tgt1": map[string]interface{}{"plugin": "my-plugin"},
	})
	got := GetServices()
	if _, ok := got["tgt1"]; !ok {
		t.Error("GetServices() missing key tgt1 from targets")
	}
	if _, ok := got["svc1"]; ok {
		t.Error("GetServices() included svc1 from services; targets should win, not merge")
	}
}

func TestGetServicePlugin_TargetsAlias(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("targets", map[string]interface{}{
		"tgt1": map[string]interface{}{"plugin": "ossf/pvtr-github-repo-scanner", "version": "v1.4.0"},
	})
	if got := GetServicePlugin("tgt1"); got != "ossf/pvtr-github-repo-scanner" {
		t.Errorf("GetServicePlugin(%q) = %q, want ossf/pvtr-github-repo-scanner", "tgt1", got)
	}
	if got := GetServiceVersion("tgt1"); got != "1.4.0" {
		t.Errorf("GetServiceVersion(%q) = %q, want 1.4.0", "tgt1", got)
	}
}

func BenchmarkGetVar_Hit(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = testConfig.GetVar("stringKey")
	}
}

func BenchmarkGetVar_Miss(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = testConfig.GetVar("doesNotExist")
	}
}

func BenchmarkGetString(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetString("stringKey")
	}
}

func BenchmarkGetInt(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetInt("intKey")
	}
}

func BenchmarkGetBool(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetBool("boolKey")
	}
}

func BenchmarkGetMap(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetMap("map[string]interface {}Key")
	}
}

func BenchmarkGetStringSlice(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetStringSlice("[]stringKey")
	}
}

func BenchmarkGetIntSlice(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetIntSlice("[]intKey")
	}
}

func BenchmarkGetString_TypeMismatch(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = testConfig.GetString("intKey")
	}
}

func TestSliceGettersReadListsFromYAMLConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
vars:
  names: [alpha, beta]
  ports: [80, 443]
  flags: [true, false]
  mixed: [alpha, 1]
  empty: []
`))
	if err != nil {
		t.Fatalf("reading config: %v", err)
	}
	c := NewConfig(nil)

	if got, want := c.GetStringSlice("names"), []string{"alpha", "beta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("GetStringSlice(names) = %v, want %v", got, want)
	}
	if got, want := c.GetIntSlice("ports"), []int{80, 443}; !reflect.DeepEqual(got, want) {
		t.Errorf("GetIntSlice(ports) = %v, want %v", got, want)
	}
	if got, want := c.GetBoolSlice("flags"), []bool{true, false}; !reflect.DeepEqual(got, want) {
		t.Errorf("GetBoolSlice(flags) = %v, want %v", got, want)
	}
	if got := c.GetStringSlice("mixed"); got != nil {
		t.Errorf("GetStringSlice(mixed) = %v, want nil for a list with a non-string element", got)
	}
	if got := c.GetIntSlice("names"); got != nil {
		t.Errorf("GetIntSlice(names) = %v, want nil for a list of strings", got)
	}
	if got := c.GetStringSlice("empty"); got == nil || len(got) != 0 {
		t.Errorf("GetStringSlice(empty) = %#v, want an empty slice", got)
	}
}

func TestGetIntSliceReadsJSONAndTOMLNumbers(t *testing.T) {
	cases := []struct {
		format string
		config string
	}{
		{"json", `{"vars": {"ports": [80, 443], "fractional": [1.5], "names": ["a"]}}`},
		{"toml", "[vars]\nports = [80, 443]\nfractional = [1.5]\nnames = [\"a\"]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.format, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.SetConfigType(tc.format)
			if err := viper.ReadConfig(bytes.NewBufferString(tc.config)); err != nil {
				t.Fatalf("reading config: %v", err)
			}
			c := NewConfig(nil)

			if got, want := c.GetIntSlice("ports"), []int{80, 443}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetIntSlice(ports) = %v, want %v", got, want)
			}
			if got := c.GetIntSlice("fractional"); got != nil {
				t.Errorf("GetIntSlice(fractional) = %v, want nil for a non-whole number", got)
			}
			if got := c.GetIntSlice("names"); got != nil {
				t.Errorf("GetIntSlice(names) = %v, want nil for a list of strings", got)
			}
		})
	}
}

func TestToInt(t *testing.T) {
	cases := []struct {
		in   interface{}
		want int
		ok   bool
	}{
		{7, 7, true},
		{int64(-3), -3, true},
		{uint8(9), 9, true},
		{float64(443), 443, true},
		{1.5, 0, false},
		{1e300, 0, false},
		{uint64(math.MaxUint64), 0, false},
		{"7", 0, false},
	}
	for _, tc := range cases {
		got, ok := toInt(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("toInt(%#v) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
