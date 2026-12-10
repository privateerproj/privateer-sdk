package config

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/viper"
)

func TestIntValue(t *testing.T) {
	type named int32
	for _, tc := range []struct {
		name string
		val  interface{}
		want int
		ok   bool
	}{
		{"int", 7, 7, true},
		{"negative int", -7, -7, true},
		{"int8", int8(-8), -8, true},
		{"int16", int16(16), 16, true},
		{"int32", int32(32), 32, true},
		{"int64, as TOML gives", int64(64), 64, true},
		{"named integer type", named(5), 5, true},
		{"uint", uint(3), 3, true},
		{"uint8", uint8(255), 255, true},
		{"uint64 in range", uint64(1 << 20), 1 << 20, true},
		{"uint64 above MaxInt", uint64(math.MaxUint64), 0, false},
		{"float64 whole, as JSON gives", float64(2), 2, true},
		{"float64 negative whole", float64(-3), -3, true},
		{"float64 zero", float64(0), 0, true},
		{"float64 negative zero", math.Copysign(0, -1), 0, true},
		{"float32 whole", float32(4), 4, true},
		{"float64 fraction", 2.5, 0, false},
		{"float64 tiny fraction", 1.0000001, 0, false},
		{"float64 large whole", float64(1 << 30), 1 << 30, true},
		{"float64 at 2^63", float64(1 << 63), 0, false},
		{"float64 far out of range", 1e30, 0, false},
		{"NaN", math.NaN(), 0, false},
		{"+Inf", math.Inf(1), 0, false},
		{"-Inf", math.Inf(-1), 0, false},
		{"numeric string, as the environment gives", "5", 5, true},
		{"negative numeric string", "-12", -12, true},
		{"numeric string with spaces", " 42\n", 42, true},
		{"numeric string with a plus sign", "+3", 3, true},
		{"string with a fraction", "2.0", 0, false},
		{"hex string", "0x10", 0, false},
		{"string with an exponent", "1e3", 0, false},
		{"string with a unit", "5s", 0, false},
		{"empty string", "", 0, false},
		{"string out of range", "99999999999999999999", 0, false},
		{"word", "five", 0, false},
		{"bool", true, 0, false},
		{"nil", nil, 0, false},
		{"slice", []int{1}, 0, false},
		{"map", map[string]interface{}{"a": 1}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := intValue(tc.val)
			if got != tc.want || ok != tc.ok {
				t.Errorf("intValue(%#v) = %d, %v; want %d, %v", tc.val, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestIntValue_PlatformBounds checks the edges of int, which is 32 or 64 bits
// wide depending on the platform: the largest and smallest int convert from
// every kind, and one past them is refused rather than wrapped.
func TestIntValue_PlatformBounds(t *testing.T) {
	type boundCase struct {
		name string
		val  interface{}
		want int
		ok   bool
	}
	maxInt, minInt := int64(math.MaxInt), int64(math.MinInt)
	cases := []boundCase{
		{"int64 max int", maxInt, math.MaxInt, true},
		{"int64 min int", minInt, math.MinInt, true},
		{"uint64 max int", uint64(maxInt), math.MaxInt, true},
		{"uint64 one past max int", uint64(maxInt) + 1, 0, false},
		// The smallest int is a power of two, so it is exact as a float64.
		{"float64 min int", float64(minInt), math.MinInt, true},
		{"float64 twice min int", 2 * float64(minInt), 0, false},
	}
	if strconv.IntSize == 32 {
		cases = append(cases,
			boundCase{"int64 one past max int", maxInt + 1, 0, false},
			boundCase{"float64 2^40", float64(1 << 40), 0, false},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := intValue(tc.val)
			if got != tc.want || ok != tc.ok {
				t.Errorf("intValue(%#v) = %d, %v; want %d, %v", tc.val, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestBoolValue(t *testing.T) {
	for _, tc := range []struct {
		val  interface{}
		want bool
		ok   bool
	}{
		{true, true, true},
		{false, false, true},
		{"true", true, true},
		{"TRUE", true, true},
		{"True", true, true},
		{"t", true, true},
		{"1", true, true},
		{" true\n", true, true},
		{"false", false, true},
		{"FALSE", false, true},
		{"f", false, true},
		{"0", false, true},
		{"maybe", false, false},
		{"", false, false},
		{"2", false, false},
		{1, false, false},
		{float64(1), false, false},
		{nil, false, false},
	} {
		got, ok := boolValue(tc.val)
		if got != tc.want || ok != tc.ok {
			t.Errorf("boolValue(%#v) = %v, %v; want %v, %v", tc.val, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLookupIntAndBool(t *testing.T) {
	c := Config{Vars: map[string]interface{}{
		"zero": 0, "count": float64(3), "env": "4", "fraction": 1.5, "word": "many",
		"off": false, "on": "true", "maybe": "perhaps",
	}}
	for key, want := range map[string]struct {
		value int
		ok    bool
	}{
		"zero": {0, true}, "count": {3, true}, "env": {4, true},
		"fraction": {0, false}, "word": {0, false}, "missing": {0, false},
	} {
		got, ok := c.LookupInt(key)
		if got != want.value || ok != want.ok {
			t.Errorf("LookupInt(%q) = %d, %v; want %d, %v", key, got, ok, want.value, want.ok)
		}
		if g := c.GetInt(key); g != want.value {
			t.Errorf("GetInt(%q) = %d, want %d", key, g, want.value)
		}
	}
	for key, want := range map[string]struct {
		value bool
		ok    bool
	}{
		"off": {false, true}, "on": {true, true}, "maybe": {false, false}, "missing": {false, false}, "count": {false, false},
	} {
		got, ok := c.LookupBool(key)
		if got != want.value || ok != want.ok {
			t.Errorf("LookupBool(%q) = %v, %v; want %v, %v", key, got, ok, want.value, want.ok)
		}
		if g := c.GetBool(key); g != want.value {
			t.Errorf("GetBool(%q) = %v, want %v", key, g, want.value)
		}
	}
}

// configFiles are one run config written in each format viper reads by file
// extension, with an int and a bool var at the top level and one of each on
// the target.
var configFiles = map[string]string{
	"config.yaml": `
vars:
  min_reviewers: 2
  strict: true
targets:
  svc:
    plugin: p
    policy: {catalogs: [c], applicability: [a]}
    vars:
      max_age_days: 90
      archived_ok: false
`,
	"config.json": `{
  "vars": {"min_reviewers": 2, "strict": true},
  "targets": {"svc": {"plugin": "p", "policy": {"catalogs": ["c"], "applicability": ["a"]},
    "vars": {"max_age_days": 90, "archived_ok": false}}}
}`,
	"config.toml": `
[vars]
min_reviewers = 2
strict = true

[targets.svc]
plugin = "p"

[targets.svc.policy]
catalogs = ["c"]
applicability = ["a"]

[targets.svc.vars]
max_age_days = 90
archived_ok = false
`,
}

// readConfigFile resets viper, reads the named config the way pvtr and a
// plugin do, by path, and builds the target's Config.
func readConfigFile(t *testing.T, name string) Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(configFiles[name]), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	viper.Set("service", "svc")
	c := NewConfig([]string{"min_reviewers", "strict", "max_age_days", "archived_ok"})
	if c.Error != nil {
		t.Fatalf("%s: %v", name, c.Error)
	}
	return c
}

// Every config format gives the same values through the typed getters, at
// both the top level and the target level.
func TestGetters_EveryConfigFormat(t *testing.T) {
	for name := range configFiles {
		t.Run(name, func(t *testing.T) {
			c := readConfigFile(t, name)
			if got := c.GetInt("min_reviewers"); got != 2 {
				t.Errorf("GetInt(min_reviewers) = %d, want 2 (stored as %s)", got, typeOf(c, "min_reviewers"))
			}
			if got := c.GetInt("max_age_days"); got != 90 {
				t.Errorf("GetInt(max_age_days) = %d, want 90 (stored as %s)", got, typeOf(c, "max_age_days"))
			}
			if !c.GetBool("strict") {
				t.Errorf("GetBool(strict) = false, want true (stored as %s)", typeOf(c, "strict"))
			}
			if v, ok := c.LookupBool("archived_ok"); v || !ok {
				t.Errorf("LookupBool(archived_ok) = %v, %v; want an explicit false", v, ok)
			}
		})
	}
}

func typeOf(c Config, key string) string {
	_, typ := c.GetVar(key)
	return typ
}

// The typed getters must read a config the way viper reads the same key: for
// each format, GetInt and GetBool give what viper.GetInt and viper.GetBool give
// for the var's path in the file. Viper converts with its own code (spf13/cast),
// so it checks the getters independently.
func TestGetters_AgreeWithViper(t *testing.T) {
	paths := map[string]string{
		"min_reviewers": "vars.min_reviewers",
		"strict":        "vars.strict",
		"max_age_days":  "targets.svc.vars.max_age_days",
		"archived_ok":   "targets.svc.vars.archived_ok",
	}
	for name := range configFiles {
		t.Run(name, func(t *testing.T) {
			c := readConfigFile(t, name)
			for key, path := range paths {
				if typeOf(c, key) == "bool" {
					if got, want := c.GetBool(key), viper.GetBool(path); got != want {
						t.Errorf("GetBool(%s) = %v, viper.GetBool(%s) = %v", key, got, path, want)
					}
					continue
				}
				if got, want := c.GetInt(key), viper.GetInt(path); got != want {
					t.Errorf("GetInt(%s) = %d, viper.GetInt(%s) = %d", key, got, path, want)
				}
			}
		})
	}
}

// A var set only through the environment arrives as a string. The getters
// read it whether it is set for every target or for this one.
func TestGetters_VarsSetOnlyInTheEnvironment(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"every target": {"PVTR_VARS_MIN_REVIEWERS": "3", "PVTR_VARS_STRICT": "true"},
		"this target":  {"PVTR_TARGETS_SVC_VARS_MIN_REVIEWERS": "3", "PVTR_TARGETS_SVC_VARS_STRICT": "TRUE"},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			for k, v := range env {
				t.Setenv(k, v)
			}
			viper.Set("service", "svc")
			viper.Set("policy.catalogs", []string{"c"})
			viper.Set("policy.applicability", []string{"a"})
			c := NewConfig([]string{"min_reviewers", "strict"})
			if c.Error != nil {
				t.Fatal(c.Error)
			}
			if got := c.GetInt("min_reviewers"); got != 3 {
				t.Errorf("GetInt = %d, want 3 (stored as %s)", got, typeOf(c, "min_reviewers"))
			}
			if !c.GetBool("strict") {
				t.Errorf("GetBool = false, want true (stored as %s)", typeOf(c, "strict"))
			}
		})
	}
}

// An environment override of a var a config file sets is converted to the
// file's type, which for JSON and TOML is not int. The getters read it.
func TestGetters_EnvironmentOverridesAFile(t *testing.T) {
	for name := range configFiles {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PVTR_VARS_MIN_REVIEWERS", "5")
			t.Setenv("PVTR_TARGETS_SVC_VARS_ARCHIVED_OK", "true")
			c := readConfigFile(t, name)
			if got := c.GetInt("min_reviewers"); got != 5 {
				t.Errorf("GetInt = %d, want the override 5 (stored as %s)", got, typeOf(c, "min_reviewers"))
			}
			if !c.GetBool("archived_ok") {
				t.Errorf("GetBool = false, want the override true (stored as %s)", typeOf(c, "archived_ok"))
			}
		})
	}
}

// A malformed value still reads as zero, as before, rather than as a nearby
// number.
func TestGetters_MalformedValuesReadAsZero(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("json")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"vars": {"half": 2.5, "huge": 1e30, "word": "many", "list": [1], "flag": "sometimes"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	viper.Set("service", "svc")
	c := NewConfig(nil)
	for _, key := range []string{"half", "huge", "word", "list", "missing"} {
		if got, ok := c.LookupInt(key); got != 0 || ok {
			t.Errorf("LookupInt(%s) = %d, %v; want 0, false", key, got, ok)
		}
	}
	if got, ok := c.LookupBool("flag"); got || ok {
		t.Errorf("LookupBool(flag) = %v, %v; want false, false", got, ok)
	}
}

// The largest and smallest ints survive a round trip through a string, as
// they would through the environment.
func TestGetInt_Bounds(t *testing.T) {
	c := Config{Vars: map[string]interface{}{
		"max": strconv.Itoa(math.MaxInt),
		"min": strconv.Itoa(math.MinInt),
	}}
	if got := c.GetInt("max"); got != math.MaxInt {
		t.Errorf("GetInt(max) = %d", got)
	}
	if got := c.GetInt("min"); got != math.MinInt {
		t.Errorf("GetInt(min) = %d", got)
	}
}
