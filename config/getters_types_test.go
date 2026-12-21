package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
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

func TestSliceGetters_TypedAndEdgeCases(t *testing.T) {
	t.Run("typed slices and nil vs empty", func(t *testing.T) {
		var nilStrs []string
		var nilInts []int
		var nilBools []bool
		var nilAny []interface{}

		c := Config{Vars: map[string]interface{}{
			"typed_strs":     []string{"alpha", "beta"},
			"typed_ints":     []int{80, 443},
			"typed_bools":    []bool{true, false},
			"empty_typed":    []string{},
			"empty_any":      []interface{}{},
			"nil_strs":       nilStrs,
			"nil_ints":       nilInts,
			"nil_bools":      nilBools,
			"nil_any":        nilAny,
			"int64_slice":    []int64{10, 20},
			"float64_whole":  []float64{1, 2},
			"float64_frac":   []float64{1, 2.5},
			"comma_string":   "alpha,beta",
			"scalar_int":     42,
			"scalar_bool":    true,
			"map_val":        map[string]interface{}{"a": 1},
			"mixed_strs":     []interface{}{"alpha", 42},
			"nil_elem_str":   []interface{}{"alpha", nil},
			"mixed_int_str":  []interface{}{80, "443"},
			"mixed_int_bool": []interface{}{80, true},
			"nil_elem_int":   []interface{}{80, nil},
			"frac_any":       []interface{}{80, 2.5},
			"nan_any":        []interface{}{80, math.NaN()},
			"inf_any":        []interface{}{80, math.Inf(1)},
			"huge_float":     []interface{}{80, 1e30},
			"at_2_63":        []interface{}{80, float64(1 << 63)},
			"uint64_max":     []interface{}{uint64(1), uint64(math.MaxUint64)},
			"mixed_bool_str": []interface{}{true, "false"},
			"mixed_bool_int": []interface{}{true, 1},
			"nil_elem_bool":  []interface{}{true, nil},
		}}

		if got, want := c.GetStringSlice("typed_strs"), []string{"alpha", "beta"}; !reflect.DeepEqual(got, want) {
			t.Errorf("GetStringSlice(typed_strs) = %#v, want %#v", got, want)
		}
		if got, want := c.GetIntSlice("typed_ints"), []int{80, 443}; !reflect.DeepEqual(got, want) {
			t.Errorf("GetIntSlice(typed_ints) = %#v, want %#v", got, want)
		}
		if got, want := c.GetBoolSlice("typed_bools"), []bool{true, false}; !reflect.DeepEqual(got, want) {
			t.Errorf("GetBoolSlice(typed_bools) = %#v, want %#v", got, want)
		}

		for _, key := range []string{"empty_typed", "empty_any"} {
			if got := c.GetStringSlice(key); got == nil || len(got) != 0 {
				t.Errorf("GetStringSlice(%s) = %#v, want non-nil empty slice", key, got)
			}
		}
		if got := c.GetIntSlice("empty_any"); got == nil || len(got) != 0 {
			t.Errorf("GetIntSlice(empty_any) = %#v, want non-nil empty slice", got)
		}
		if got := c.GetBoolSlice("empty_any"); got == nil || len(got) != 0 {
			t.Errorf("GetBoolSlice(empty_any) = %#v, want non-nil empty slice", got)
		}

		for _, key := range []string{"missing", "nil_strs", "nil_any", "comma_string", "scalar_int", "scalar_bool", "map_val", "typed_ints", "typed_bools", "mixed_strs", "nil_elem_str"} {
			if got := c.GetStringSlice(key); got != nil {
				t.Errorf("GetStringSlice(%s) = %#v, want nil", key, got)
			}
		}

		if got, want := c.GetIntSlice("int64_slice"), []int{10, 20}; !reflect.DeepEqual(got, want) {
			t.Errorf("GetIntSlice(int64_slice) = %#v, want %#v", got, want)
		}
		if got, want := c.GetIntSlice("float64_whole"), []int{1, 2}; !reflect.DeepEqual(got, want) {
			t.Errorf("GetIntSlice(float64_whole) = %#v, want %#v", got, want)
		}
		for _, key := range []string{"missing", "nil_ints", "nil_any", "comma_string", "scalar_int", "scalar_bool", "map_val", "typed_strs", "typed_bools", "float64_frac", "mixed_int_str", "mixed_int_bool", "nil_elem_int", "frac_any", "nan_any", "inf_any", "huge_float", "at_2_63", "uint64_max"} {
			if got := c.GetIntSlice(key); got != nil {
				t.Errorf("GetIntSlice(%s) = %#v, want nil", key, got)
			}
		}

		for _, key := range []string{"missing", "nil_bools", "nil_any", "comma_string", "scalar_int", "scalar_bool", "map_val", "typed_strs", "typed_ints", "mixed_bool_str", "mixed_bool_int", "nil_elem_bool"} {
			if got := c.GetBoolSlice(key); got != nil {
				t.Errorf("GetBoolSlice(%s) = %#v, want nil", key, got)
			}
		}
	})
}

var sliceConfigFiles = map[string]string{
	"config.yaml": `
vars:
  names: [alpha, beta]
  ports: [80, 443]
  flags: [true, false]
  empty: []
  nullval:
  mixed_str: [alpha, 1]
  mixed_int: [80, "443"]
  frac_int: [80, 2.5]
  mixed_bool: [true, "false"]
targets:
  svc:
    plugin: p
    policy: {catalogs: [c], applicability: [a]}
    vars:
      target_names: [gamma, delta]
      target_ports: [8080, 8443]
      target_flags: [false, true]
`,
	"config.json": `{
  "vars": {
    "names": ["alpha", "beta"],
    "ports": [80, 443],
    "flags": [true, false],
    "empty": [],
    "nullval": null,
    "mixed_str": ["alpha", 1],
    "mixed_int": [80, "443"],
    "frac_int": [80, 2.5],
    "huge_int": [80, 1e30],
    "mixed_bool": [true, "false"]
  },
  "targets": {
    "svc": {
      "plugin": "p",
      "policy": {"catalogs": ["c"], "applicability": ["a"]},
      "vars": {
        "target_names": ["gamma", "delta"],
        "target_ports": [8080, 8443],
        "target_flags": [false, true]
      }
    }
  }
}`,
	"config.toml": `
[vars]
names = ["alpha", "beta"]
ports = [80, 443]
flags = [true, false]
empty = []
mixed_str = ["alpha", 1]
mixed_int = [80, "443"]
frac_int = [80, 2.5]
mixed_bool = [true, "false"]

[targets.svc]
plugin = "p"

[targets.svc.policy]
catalogs = ["c"]
applicability = ["a"]

[targets.svc.vars]
target_names = ["gamma", "delta"]
target_ports = [8080, 8443]
target_flags = [false, true]
`,
}

func TestSliceGetters_DecodedConfigFormats(t *testing.T) {
	for name, body := range sliceConfigFiles {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			viper.SetConfigFile(path)
			if err := viper.ReadInConfig(); err != nil {
				t.Fatalf("reading %s: %v", name, err)
			}
			viper.Set("service", "svc")
			c := NewConfig(nil)
			if c.Error != nil {
				t.Fatalf("%s: %v", name, c.Error)
			}

			if got, want := c.GetStringSlice("names"), []string{"alpha", "beta"}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetStringSlice(names) = %#v, want %#v", got, want)
			}
			if got, want := c.GetIntSlice("ports"), []int{80, 443}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetIntSlice(ports) = %#v, want %#v", got, want)
			}
			if got, want := c.GetBoolSlice("flags"), []bool{true, false}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetBoolSlice(flags) = %#v, want %#v", got, want)
			}

			if got, want := c.GetStringSlice("target_names"), []string{"gamma", "delta"}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetStringSlice(target_names) = %#v, want %#v", got, want)
			}
			if got, want := c.GetIntSlice("target_ports"), []int{8080, 8443}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetIntSlice(target_ports) = %#v, want %#v", got, want)
			}
			if got, want := c.GetBoolSlice("target_flags"), []bool{false, true}; !reflect.DeepEqual(got, want) {
				t.Errorf("GetBoolSlice(target_flags) = %#v, want %#v", got, want)
			}

			if got := c.GetStringSlice("empty"); got == nil || len(got) != 0 {
				t.Errorf("GetStringSlice(empty) = %#v, want non-nil empty slice", got)
			}
			if got := c.GetIntSlice("empty"); got == nil || len(got) != 0 {
				t.Errorf("GetIntSlice(empty) = %#v, want non-nil empty slice", got)
			}
			if got := c.GetBoolSlice("empty"); got == nil || len(got) != 0 {
				t.Errorf("GetBoolSlice(empty) = %#v, want non-nil empty slice", got)
			}

			if got := c.GetIntSlice("frac_int"); got != nil {
				t.Errorf("GetIntSlice(frac_int) = %#v, want nil", got)
			}
			if got := c.GetStringSlice("missing"); got != nil {
				t.Errorf("GetStringSlice(missing) = %#v, want nil", got)
			}

			if name != "config.toml" {
				if got := c.GetStringSlice("nullval"); got != nil {
					t.Errorf("nullval = %#v, want nil", got)
				}
			}
			for _, fn := range []struct {
				key string
				got interface{}
			}{
				{"mixed_str", c.GetStringSlice("mixed_str")},
				{"mixed_int", c.GetIntSlice("mixed_int")},
				{"mixed_bool", c.GetBoolSlice("mixed_bool")},
			} {
				if !reflect.ValueOf(fn.got).IsNil() {
					t.Errorf("%s = %#v, want nil", fn.key, fn.got)
				}
			}
			if name == "config.json" {
				if got := c.GetIntSlice("huge_int"); got != nil {
					t.Errorf("GetIntSlice(huge_int) = %#v, want nil", got)
				}
			}
		})
	}
}
