package config

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// GetBinariesPath returns the path to the directory where plugins (and the
// catalogs they declare) are installed. It reads from the same viper state as
// NewConfig (e.g. after command.ReadConfig()); when nothing is configured it
// falls back to ~/.privateer/bin, the harness default, so a plugin run on its
// own (e.g. its debug subcommand) looks where `pvtr install` wrote.
func GetBinariesPath() string {
	if p := viper.GetString("binaries-path"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".privateer", "bin")
	}
	return filepath.Join(home, ".privateer", "bin")
}

// AutoInstall reports whether runtime autoinstall is enabled (the "autoinstall"
// config key, also settable via the PVTR_AUTOINSTALL environment variable). When
// true, a harness preflight installs any config-requested plugins that are
// missing locally before the run, so a single `pvtr run` can install-and-run
// without a separate `pvtr install` step (e.g. in CI).
// It reads from the same viper state as NewConfig (e.g. after command.ReadConfig()).
func AutoInstall() bool {
	return viper.GetBool("autoinstall")
}

// RequireSignedPlugins reports whether only signature-verified plugins may be
// installed and run (the "require-signed-plugins" config key, also settable via
// the PVTR_REQUIRE_SIGNED_PLUGINS environment variable or the
// --require-signed-plugins flag). When true, installing a local binary is
// refused, and `pvtr run` refuses any plugin whose manifest entry lacks a
// verified signer identity or a recorded binary digest. Failures are loud
// errors, never silent skips.
//
// The value fails closed: only an unset key, a false boolean, a string that
// strconv.ParseBool reads as false, or a numeric zero turns the policy off.
// Anything else, such as "yes", "on" or a typo, turns it on, so a value the
// operator meant as on cannot silently disable signature checks.
func RequireSignedPlugins() bool {
	return failClosedBool(viper.Get("require-signed-plugins"))
}

// failClosedBool reads v as a boolean that is on unless v is clearly off.
func failClosedBool(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return err != nil || b
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() != 0
	default:
		return true
	}
}

// targetFlags holds the flag set registered by command.SetRunFlags so
// TargetName can rank an explicitly passed --target/--service above env and
// config values. Viper cannot arbitrate that itself: "target" and "service"
// are distinct keys, so its per-key flag-over-env precedence never compares
// one key's flag against the other key's env var.
var targetFlags *pflag.FlagSet

// BindTargetFlags registers the flag set containing the "target" and "service"
// flags so TargetName can give explicitly passed flags top precedence.
func BindTargetFlags(fs *pflag.FlagSet) {
	targetFlags = fs
}

// changedFlagValue returns the named flag's value only when the flag was
// explicitly set on the command line.
func changedFlagValue(name string) (string, bool) {
	if targetFlags == nil {
		return "", false
	}
	f := targetFlags.Lookup(name)
	if f == nil || !f.Changed {
		return "", false
	}
	return f.Value.String(), true
}

// TargetName returns the name of the target being executed, resolved from the
// "target" key with fallback to the legacy "service" alias. Explicitly passed
// flags outrank env and config values regardless of which alias they use, so a
// plugin subprocess launched with --service is immune to an inherited
// PVTR_TARGET and an operator's -s overrides a config-file target. Within the
// same tier, "target" wins over "service".
func TargetName() string {
	if name, ok := changedFlagValue("target"); ok && name != "" {
		return name
	}
	if name, ok := changedFlagValue("service"); ok && name != "" {
		return name
	}
	if name := viper.GetString("target"); name != "" {
		return name
	}
	return viper.GetString("service")
}

// targetsKey returns the config key holding the target definitions: "targets"
// when it holds a non-empty map, otherwise the legacy "services" alias. When
// both maps are populated, "targets" wins outright; the two maps are never
// merged. Gating on a non-empty map rather than key presence keeps a stray
// PVTR_TARGETS env var, an emptied-out `targets:` block, or a mistyped scalar
// from silently masking a populated `services:` map.
func targetsKey() string {
	if len(viper.GetStringMap("targets")) > 0 {
		return "targets"
	}
	return "services"
}

// GetServices returns the targets map from config (target name -> target config),
// read from the "targets" key or its legacy "services" alias.
// It reads from the same viper state as NewConfig (e.g. after command.ReadConfig()).
func GetServices() map[string]interface{} {
	return viper.GetStringMap(targetsKey())
}

// GetServicePlugin returns the plugin name for the given service.
// It reads from the same viper state as NewConfig (e.g. after command.ReadConfig()).
func GetServicePlugin(serviceName string) string {
	return viper.GetString(targetsKey() + "." + serviceName + ".plugin")
}

// GetServiceVersion returns the optional pinned plugin version for the given
// service. An empty string means "use the latest installed version".
// It reads from the same viper state as NewConfig (e.g. after command.ReadConfig()).
//
// The value is normalized to the bare form the manifest and grc.store both use
// (a single leading "v" before a semver is stripped, so config's "v1.4.0" and
// "1.4.0" are equivalent). Without this, an exact-match lookup against a manifest
// keyed on bare versions would miss, and a hub release-list lookup would reject
// the "v"-prefixed string — surfacing a confusing "no version" error for what is
// just a formatting difference.
func GetServiceVersion(serviceName string) string {
	return normalizeVersion(viper.GetString(targetsKey() + "." + serviceName + ".version"))
}

// GetServiceTimeout returns how long the plugin for the given service may run
// before pvtr run stops it: the target's own "timeout", else the top-level
// "timeout" (also set by --timeout or PVTR_TIMEOUT). The value is a Go
// duration such as "30m" or "1h30m"; 0, or none set, means no limit. A target's
// own timeout wins over the top-level one, as for loglevel, so "timeout: 0" on
// a target lifts a top-level limit for it.
// It reads from the same viper state as NewConfig (e.g. after command.ReadConfig()).
func GetServiceTimeout(serviceName string) (time.Duration, error) {
	key := targetsKey() + "." + serviceName + ".timeout"
	if !viper.IsSet(key) {
		key = "timeout"
	}
	return parseTimeout(key, viper.Get(key))
}

// parseTimeout reads a timeout setting. A string must be a Go duration; a
// number is read only when it is 0, since a bare number has no unit.
func parseTimeout(key string, value interface{}) (time.Duration, error) {
	var text string
	switch v := value.(type) {
	case nil:
		return 0, nil
	case string:
		text = strings.TrimSpace(v)
	case int, int64, float64:
		if fmt.Sprint(v) == "0" {
			return 0, nil
		}
		return 0, fmt.Errorf("%s is %v, which has no unit; use a duration such as \"%vm\" or \"%vs\"", key, v, v, v)
	default:
		return 0, fmt.Errorf("%s is %v, not a duration such as \"30m\"", key, v)
	}
	if text == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%s is %q, not a duration such as \"30m\" or \"1h30m\"", key, text)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s is %q; it must not be negative (0 means no limit)", key, text)
	}
	return d, nil
}

// normalizeVersion strips a single leading "v" when it precedes a digit (the
// semver convention, e.g. "v1.4.0" -> "1.4.0"), leaving non-semver values like a
// branch name "vnext" or an empty string untouched.
func normalizeVersion(version string) string {
	if len(version) >= 2 && version[0] == 'v' && version[1] >= '0' && version[1] <= '9' {
		return strings.TrimPrefix(version, "v")
	}
	return version
}

// GetVar retrieves the value associated with the given key from the Config's Vars map.
// It returns the value as an interface{} and a string representing the type of the value.
// Useful for debugging in the event that a value is not being retrieved as expected.
//
// A key that is not in Vars as given is looked up again in lower case, because
// viper lowercases the keys it reads from a config file: GetVar("apiToken")
// finds a var the config sets as apiToken. Every getter below reads through
// GetVar, so the same holds for them. Code that reads Vars directly sees the
// lower case keys.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - interface{}: The value associated with the key.
//   - string: The type of the value associated with the key. If the key does not exist, it returns "missing".
func (c *Config) GetVar(key string) (interface{}, string) {
	val, ok := lookupVar(c.Vars, key)
	if !ok {
		return nil, "missing"
	}
	return val, fmt.Sprintf("%T", val)
}

// GetString retrieves the value associated with the given key from the Config object.
// If the value is not of type string, it returns an empty string.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - string: The value associated with the key, or an empty string if the value is not of type string.
func (c *Config) GetString(key string) string {
	val, valType := c.GetVar(key)
	if valType != "string" {
		return ""
	}
	return val.(string)
}

// GetInt retrieves the value associated with the given key as an integer.
// The type a number arrives as depends on where it was set: a YAML config
// gives an int, a JSON config a float64, a TOML config an int64, and a var set
// only through the environment (PVTR_VARS_<KEY> or
// PVTR_TARGETS_<TARGET>_VARS_<KEY>) a string. GetInt reads a whole number from
// any of them. If the value is not a whole number that fits in an int, it
// returns 0.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - int: The value associated with the key, or 0 if it is missing or not a
//     whole number that fits in an int.
func (c *Config) GetInt(key string) int {
	i, _ := c.LookupInt(key)
	return i
}

// LookupInt reads the value associated with the given key as an integer, the
// way GetInt does, and reports whether it could: ok is false when the key is
// missing or its value is not a whole number that fits in an int. Use it to
// tell an explicit 0 from a missing or malformed value.
func (c *Config) LookupInt(key string) (value int, ok bool) {
	val, _ := c.GetVar(key)
	return intValue(val)
}

// GetBool retrieves the value associated with the given key as a boolean.
// A var set only through the environment arrives as a string, so a string
// that strconv.ParseBool accepts ("true", "false", "1", "0", "t", "f" and
// their upper case forms) is read as the boolean it names. If the value is
// neither, it returns false.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - bool: The boolean value associated with the key, or false if it is
//     missing or not a boolean.
func (c *Config) GetBool(key string) bool {
	b, _ := c.LookupBool(key)
	return b
}

// LookupBool reads the value associated with the given key as a boolean, the
// way GetBool does, and reports whether it could: ok is false when the key is
// missing or its value is not a boolean. Use it to tell an explicit false from
// a missing or malformed value.
func (c *Config) LookupBool(key string) (value bool, ok bool) {
	val, _ := c.GetVar(key)
	return boolValue(val)
}

// intValue converts a var to an int. Every integer and floating point kind is
// accepted when it holds a whole number in range, and a string when
// strconv.Atoi parses it after trimming spaces. A fraction, an out of range
// number, NaN, an infinity or any other type is refused, rather than rounded
// or wrapped, so a malformed setting reads as missing instead of as a
// different number.
func intValue(val interface{}) (int, bool) {
	if s, ok := val.(string); ok {
		// Atoi returns the clamped bound along with a range error.
		i, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return 0, false
		}
		return i, true
	}
	v := reflect.ValueOf(val)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := v.Int()
		if n < math.MinInt || n > math.MaxInt {
			return 0, false
		}
		return int(n), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n := v.Uint()
		if n > math.MaxInt {
			return 0, false
		}
		return int(n), true
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		// -2^63 and 2^63 are exact in a float64, unlike math.MaxInt64, so the
		// bounds are compared as floats before converting.
		if f != math.Trunc(f) || f < -(1<<63) || f >= 1<<63 {
			return 0, false
		}
		n := int64(f)
		if n < math.MinInt || n > math.MaxInt {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}

// boolValue converts a var to a bool: a bool, or a string strconv.ParseBool
// accepts after trimming spaces.
func boolValue(val interface{}) (bool, bool) {
	switch v := val.(type) {
	case bool:
		return v, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return false, false
		}
		return b, true
	}
	return false, false
}

// GetMap retrieves a value from the configuration as a map[string]interface{}.
// It takes a key as a string and returns the corresponding value if it is of type map[string]interface{}.
// If the value is not of the expected type, it returns nil.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - map[string]interface{}: The value associated with the key if it is of the correct type
//   - nil: If the value is not of type map[string]interface{} or the key does not exist.
func (c *Config) GetMap(key string) map[string]interface{} {
	val, valType := c.GetVar(key)
	if valType != "map[string]interface {}" {
		return nil
	}
	return val.(map[string]interface{})
}

// GetStringSlice retrieves the value associated with the given key as a slice of strings.
// Both typed []string values and decoded config lists (such as YAML, JSON, or TOML
// arrays stored as []interface{}) are accepted when every element is a string.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - []string: The list of strings, or an empty slice for an explicit empty list
//   - nil: If the key is missing, not a slice, or contains any non-string element.
func (c *Config) GetStringSlice(key string) []string {
	val, _ := c.GetVar(key)
	return sliceOf(val, stringValue)
}

// GetIntSlice retrieves the value associated with the given key as a slice of integers.
// Both typed []int values and decoded config number lists (YAML int, JSON float64,
// TOML int64) are accepted when every element is a whole number that fits in an int.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - []int: The list of integers, or an empty slice for an explicit empty list
//   - nil: If the key is missing, not a slice, or contains any non-integer,
//     fractional, or out-of-range element.
func (c *Config) GetIntSlice(key string) []int {
	val, _ := c.GetVar(key)
	return sliceOf(val, intSliceValue)
}

// GetBoolSlice retrieves a slice of boolean values from the configuration
// based on the provided key. Both typed []bool values and decoded config lists
// (such as YAML, JSON, or TOML arrays stored as []interface{}) are accepted when
// every element is a boolean.
//
// Parameters:
//   - key: The key name in the config vars.
//
// Returns:
//   - []bool: The list of booleans, or an empty slice for an explicit empty list
//   - nil: If the key is missing, not a slice, or contains any non-boolean element.
func (c *Config) GetBoolSlice(key string) []bool {
	val, _ := c.GetVar(key)
	return sliceOf(val, strictBoolValue)
}

// sliceOf converts val (either an existing []T or any non-nil slice whose
// elements all satisfy convert) into a []T.
func sliceOf[T any](val interface{}, convert func(interface{}) (T, bool)) []T {
	if val == nil {
		return nil
	}
	if s, ok := val.([]T); ok {
		return s
	}
	rv := reflect.ValueOf(val)
	if rv.Kind() != reflect.Slice || rv.IsNil() {
		return nil
	}
	n := rv.Len()
	out := make([]T, n)
	for i := range n {
		elem, ok := convert(rv.Index(i).Interface())
		if !ok {
			return nil
		}
		out[i] = elem
	}
	return out
}

func stringValue(val interface{}) (string, bool) {
	s, ok := val.(string)
	return s, ok
}

func intSliceValue(val interface{}) (int, bool) {
	// Scalar GetInt accepts numeric strings for PVTR_* env vars, which cannot
	// represent config lists; reject strings here so mixed lists like [80, "443"] return nil.
	if reflect.ValueOf(val).Kind() == reflect.String {
		return 0, false
	}
	return intValue(val)
}

func strictBoolValue(val interface{}) (bool, bool) {
	b, ok := val.(bool)
	return b, ok
}
