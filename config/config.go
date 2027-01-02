// Package config provides configuration management for Privateer plugins.
package config

import (
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/utils"
	"github.com/spf13/viper"
)

const defaultServiceName = "overview"

var allowedOutputTypes = []string{"json", "yaml", "sarif", "gemara", "junit", "markdown"}

// inheritedTopLevelVarKeys are the ai_* settings. A target inherits each one it
// does not set itself from the top level of the config.
var inheritedTopLevelVarKeys = []string{
	"ai_provider",
	"ai_model",
	"ai_api_key",
	"ai_base_url",
	"ai_timeout",
	"ai_max_tokens",
}

// AIVarKeys returns the names of the ai_* settings, which targets inherit from
// the top level of the config. The slice is the caller's to change.
func AIVarKeys() []string {
	return slices.Clone(inheritedTopLevelVarKeys)
}

// Config holds the configuration for a plugin execution.
type Config struct {
	ServiceName    string // Must be unique in the config file or logs will be overwritten
	LogLevel       string
	Logger         hclog.Logger
	Write          bool
	Output         string
	IncludePayload bool
	WriteDirectory string
	Invasive       bool
	Policy         Policy
	// Vars is never serialized. Plugins often carry the Config in their payload,
	// and vars hold credentials such as tokens, so --include-payload would
	// otherwise write them into results files that get shared and published.
	Vars  map[string]interface{} `json:"-" yaml:"-"`
	Error error

	Benchmark            bool
	BenchmarkPayloadOnly bool
}

// Policy defines the control catalogs and applicability settings for a plugin.
// TODO: We will want to replace this with a Gemara layer3 object now that those are ready.
type Policy struct {
	ControlCatalogs []string
	Applicability   []string
}

// NewConfig creates a new Config instance from viper configuration.
func NewConfig(requiredVars []string) Config {
	var errs []error

	serviceName := TargetName() // the currently running target; if empty, we're probably running from core
	svcKey := targetsKey()      // "targets" or its legacy "services" alias, whichever the config uses

	write := viper.GetBool("write")                                         // defaults to true, but allow the user to disable file writing
	output := strings.ToLower(strings.TrimSpace(viper.GetString("output"))) // defaults to yaml; can be set to json, sarif, gemara, junit, or markdown
	includePayload := viper.GetBool("include-payload")                      // defaults to false; payload is omitted unless explicitly requested
	benchmark := viper.GetBool("benchmark")                                 // defaults to false
	benchmarkPayloadOnly := viper.GetBool("benchmark-payload-only")         // defaults to false; loader only, skip steps

	// viper.GetStringMap returns the map viper holds, not a copy, so the vars
	// are built in a deep copy: otherwise the target's vars and the
	// environment's would be written into viper's top-level vars, where the
	// next NewConfig in the process would read them, and every Config would
	// share one map.
	vars := cloneVars(viper.GetStringMap("vars"))
	localVars := viper.GetStringMap(fmt.Sprintf("%s.%s.vars", svcKey, serviceName))
	for key, value := range localVars {
		// Overwrite or add local vars onto the global vars
		vars[key] = cloneVar(value)
	}
	// AI settings may be declared at the top level so all services inherit them.
	// Copy them into Vars so SDK consumers that only receive config.Config still
	// see the same effective ai_* values at runtime.
	for _, key := range inheritedTopLevelVarKeys {
		if _, exists := vars[key]; exists {
			continue
		}
		if viper.IsSet(key) {
			vars[key] = cloneVar(viper.Get(key))
		}
	}

	// Overlay env vars after config vars are assembled so that environment-sourced
	// values take precedence. Keys discovered from the environment are lowercased.
	overlayEnvVars(vars, serviceName, svcKey, requiredVars)

	loglevel := resolveLogLevel(svcKey, serviceName)

	writeDir := viper.GetString("write-directory")
	if writeDir == "" {
		writeDir = defaultWritePath()
	}

	invasive := resolveInvasive(svcKey, serviceName)

	topCatalogs := viper.GetStringSlice("policy.catalogs")
	catalogs := viper.GetStringSlice(fmt.Sprintf("%s.%s.policy.catalogs", svcKey, serviceName))
	if len(catalogs) == 0 {
		catalogs = topCatalogs
	}

	topApplicability := viper.GetStringSlice("policy.applicability")
	applicability := viper.GetStringSlice(fmt.Sprintf("%s.%s.policy.applicability", svcKey, serviceName))
	if len(applicability) == 0 {
		applicability = topApplicability
	}

	if serviceName != "" && (len(applicability) == 0 || len(catalogs) == 0) {
		msg := fmt.Sprintf("invalid policy for service %s. applicability=%v catalogs=%v",
			serviceName, len(applicability), len(catalogs))
		if svcKey == "targets" && viper.IsSet("services."+serviceName) {
			msg += fmt.Sprintf("; %q is defined under the legacy services key, which is ignored because a targets key is present", serviceName)
		} else {
			msg += undefinedTargetHint(svcKey, serviceName)
		}
		errs = append(errs, errors.New(msg))
	}

	// A target's results and log go in a directory named after SafeFileName of
	// its name, so "a/b", `a\b` and "a_b" would all share one and overwrite each
	// other. Refuse that when files are written, rather than lose results.
	sharedDir := false
	if write && serviceName != "" {
		if other := targetSharingDirectory(svcKey, serviceName); other != "" {
			sharedDir = true
			errs = append(errs, fmt.Errorf("target %q would write its results and log to the same directory as target %q (%q): rename one of them",
				serviceName, other, utils.SafeFileName(serviceName)))
		}
	}

	var missingVars []string
	for _, key := range requiredVars {
		if val, ok := lookupVar(vars, key); !ok || isBlankRequiredVar(val) {
			missingVars = append(missingVars, key)
		}
	}
	if len(missingVars) > 0 {
		errs = append(errs, fmt.Errorf("missing required variables: %v", missingVars))
	}

	if output == "" {
		output = "yaml"
	} else if ok := slices.Contains(allowedOutputTypes, output); !ok {
		errs = append(errs, errors.New("bad output type, allowed output types are json, yaml, sarif, gemara, junit, or markdown"))
	}

	err := errors.Join(errs...)

	config := Config{
		ServiceName:          serviceName,
		LogLevel:             loglevel,
		WriteDirectory:       writeDir,
		Write:                write,
		Output:               output,
		IncludePayload:       includePayload,
		Invasive:             invasive,
		Benchmark:            benchmark,
		BenchmarkPayloadOnly: benchmarkPayloadOnly,
		Policy: Policy{
			ControlCatalogs: catalogs,
			Applicability:   applicability,
		},
		Vars:  vars,
		Error: err,
	}
	if serviceName == "" {
		serviceName = defaultServiceName
	}
	// An empty ServiceName means the core binary, which logs to stderr only.
	// A target that shares its directory with another also logs to stderr only,
	// so refusing it does not create or truncate that target's log file.
	config.setupLogging(serviceName, output == "json", config.ServiceName != "" && !sharedDir)
	printSanitizedVars(config.Logger, vars)
	config.Logger.Trace("Creating a new config instance for service",
		"serviceName", serviceName,
		"loglevel", loglevel,
		"write", write,
		"write-directory", writeDir,
		"invasive", invasive,
		"applicability", applicability,
		"control-catalogs", catalogs,
		"output", output,
	)
	return config
}

// targetSharingDirectory returns another target in the config whose name maps to
// the same directory as name under utils.SafeFileName, or "" when none does. The
// first in sorted order is returned, so the message is the same on every run.
// Viper lowercases config map keys while TargetName keeps the caller's casing,
// so comparisons fold case to catch collisions without colliding with itself.
func targetSharingDirectory(svcKey, name string) string {
	safe := utils.SafeFileName(name)
	for _, other := range slices.Sorted(maps.Keys(viper.GetStringMap(svcKey))) {
		if !strings.EqualFold(other, name) && strings.EqualFold(utils.SafeFileName(other), safe) {
			return other
		}
	}
	return ""
}

// pluginMagicCookieKey is the handshake env var go-plugin sets when a harness
// (pvtr) launches a plugin subprocess (mirrors shared.GetHandshakeConfig).
// Declared here rather than importing shared to keep go-plugin/gRPC out of
// package config's dependency closure.
const pluginMagicCookieKey = "PVTR_MAGIC_COOKIE_KEY"

// resolveLogLevel resolves loglevel following documented precedence:
// explicit --loglevel flag > PVTR_LOGLEVEL env var > target-level config >
// top-level config / flag default > "Error".
//
// Inside a go-plugin subprocess (PVTR_MAGIC_COOKIE_KEY set), the --loglevel
// flag is not treated as a top-tier override: older pvtr releases always
// forward --loglevel=<default> (usually "error"), which would otherwise shadow
// per-target loglevel in config.yml. Newer pvtr releases pass an explicit
// --loglevel flag as PVTR_LOGLEVEL in the subprocess environment instead.
func resolveLogLevel(svcKey, serviceName string) string {
	if os.Getenv(pluginMagicCookieKey) == "" {
		if lvl, ok := configload.ChangedFlagValue("loglevel"); ok {
			if lvl = strings.TrimSpace(lvl); lvl != "" {
				return lvl
			}
		}
	}
	if lvl := strings.TrimSpace(os.Getenv("PVTR_LOGLEVEL")); lvl != "" {
		return lvl
	}
	if serviceName != "" {
		if lvl := strings.TrimSpace(viper.GetString(fmt.Sprintf("%s.%s.loglevel", svcKey, serviceName))); lvl != "" {
			return lvl
		}
	}
	if lvl := strings.TrimSpace(viper.GetString("loglevel")); lvl != "" {
		return lvl
	}
	return "Error"
}

// resolveInvasive resolves invasive following documented precedence:
// PVTR_INVASIVE env var > target-level config > top-level config > false.
func resolveInvasive(svcKey, serviceName string) bool {
	if raw := strings.TrimSpace(os.Getenv("PVTR_INVASIVE")); raw != "" {
		v, err := strconv.ParseBool(raw)
		return err == nil && v
	}
	if serviceName != "" {
		key := fmt.Sprintf("%s.%s.invasive", svcKey, serviceName)
		if viper.IsSet(key) {
			return viper.GetBool(key)
		}
	}
	return viper.GetBool("invasive")
}

// undefinedTargetHint explains a policy error that is really a wrong target
// name: the config defines targets, but none is called name. Viper lowercases
// config keys, so the match ignores case and the names are listed lowercased.
// It returns "" when the name is defined or the config defines no targets.
func undefinedTargetHint(svcKey, name string) string {
	targets := viper.GetStringMap(svcKey)
	if len(targets) == 0 {
		return ""
	}
	if _, ok := targets[strings.ToLower(name)]; ok {
		return ""
	}
	defined := make([]string, 0, len(targets))
	for k := range targets {
		defined = append(defined, k)
	}
	slices.Sort(defined)
	return fmt.Sprintf("; target %q is not defined under %s (defined: %s)", name, svcKey, strings.Join(defined, ", "))
}

func printSanitizedVars(logger hclog.Logger, vars map[string]interface{}) {
	sanitizedVars := sanitizeVars(vars)
	logger.Trace("Using vars", "vars", sanitizedVars)
}

// normalizeVarKey uppercases a key and replaces hyphens and dots with
// underscores so it can be matched against environment variable suffixes.
func normalizeVarKey(k string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(k, "-", "_"), ".", "_"))
}

// coerceEnvValue attempts to cast an environment variable string into the type
// of an existing config value so typed getters (GetInt, GetBool, etc.) work as expected.
func coerceEnvValue(existing interface{}, val string) interface{} {
	if existing == nil {
		return val
	}
	switch existing.(type) {
	case int:
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	case int64:
		if i, err := strconv.ParseInt(val, 10, 64); err == nil {
			return i
		}
	case bool:
		if b, err := strconv.ParseBool(val); err == nil {
			return b
		}
	case float64:
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			return f
		}
	}
	return val
}

// overlayEnvVars overlays environment variables on top of vars.
// Precedence from lowest to highest:
// 1. global vars (config)
// 2. target vars (config)
// 3. PVTR_VARS_<KEY>
// 4. PVTR_SERVICES_<TARGET>_VARS_<KEY> (legacy, only when config uses services)
// 5. PVTR_TARGETS_<TARGET>_VARS_<KEY>
//
// An empty env var counts as unset, which is also how viper reads the other
// PVTR_ settings. CI systems pass a secret that is not defined as "".
func overlayEnvVars(vars map[string]interface{}, serviceName, svcKey string, requiredVars []string) {
	globalPrefix := "PVTR_VARS_"
	targetNorm := normalizeVarKey(serviceName)
	targetsPrefix := ""
	servicesPrefix := ""
	if targetNorm != "" {
		targetsPrefix = fmt.Sprintf("PVTR_TARGETS_%s_VARS_", targetNorm)
		if svcKey == "services" {
			servicesPrefix = fmt.Sprintf("PVTR_SERVICES_%s_VARS_", targetNorm)
		}
	}

	normToKeys := make(map[string][]string)
	addKey := func(norm, actual string) {
		for _, k := range normToKeys[norm] {
			if k == actual {
				return
			}
		}
		normToKeys[norm] = append(normToKeys[norm], actual)
	}

	for k := range vars {
		addKey(normalizeVarKey(k), k)
	}
	for _, k := range requiredVars {
		addKey(normalizeVarKey(k), k)
	}

	globalEnv := make(map[string]string)
	servicesEnv := make(map[string]string)
	targetsEnv := make(map[string]string)

	for _, env := range os.Environ() {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 {
			continue
		}
		rawKey, val := parts[0], parts[1]
		if val == "" {
			continue
		}
		upperKey := strings.ToUpper(rawKey)

		// Check most-specific prefixes first to avoid false matches
		// when a target name happens to start with "vars".
		if targetsPrefix != "" && strings.HasPrefix(upperKey, targetsPrefix) {
			suffix := upperKey[len(targetsPrefix):]
			targetsEnv[suffix] = val
			if _, exists := normToKeys[suffix]; !exists {
				addKey(suffix, strings.ToLower(rawKey[len(targetsPrefix):]))
			}
		} else if servicesPrefix != "" && strings.HasPrefix(upperKey, servicesPrefix) {
			suffix := upperKey[len(servicesPrefix):]
			servicesEnv[suffix] = val
			if _, exists := normToKeys[suffix]; !exists {
				addKey(suffix, strings.ToLower(rawKey[len(servicesPrefix):]))
			}
		} else if strings.HasPrefix(upperKey, globalPrefix) {
			suffix := upperKey[len(globalPrefix):]
			globalEnv[suffix] = val
			if _, exists := normToKeys[suffix]; !exists {
				addKey(suffix, strings.ToLower(rawKey[len(globalPrefix):]))
			}
		}
	}

	for norm, actualKeys := range normToKeys {
		var envVal string
		var found bool
		if val, ok := targetsEnv[norm]; ok {
			envVal = val
			found = true
		} else if val, ok := servicesEnv[norm]; ok {
			envVal = val
			found = true
		} else if val, ok := globalEnv[norm]; ok {
			envVal = val
			found = true
		}

		if found {
			for _, actualKey := range actualKeys {
				vars[actualKey] = coerceEnvValue(vars[actualKey], envVal)
			}
		}
	}
}

// defaultWritePath returns the default write directory, computed once per
// process so that every config created during a run shares the same
// timestamped log directory.
var defaultWritePath = sync.OnceValue(func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	datetime := time.Now().Local().Format(time.RFC3339)
	dirName := strings.ReplaceAll(datetime, ":", "")
	return filepath.Join(home, ".privateer", "logs", dirName)
})

// SetupLogging configures logging for the plugin with the given name and format.
func (c *Config) SetupLogging(name string, jsonFormat bool) {
	c.setupLogging(name, jsonFormat, name != defaultServiceName)
}

func (c *Config) setupLogging(name string, jsonFormat bool, writeFile bool) {
	writer := io.Writer(os.Stderr)
	if c.Write && writeFile {
		// The name is a target's, chosen by the user, and becomes a directory and a
		// file name: "owner/repo" must not become two directories, nor a name with
		// ".." leave the write directory.
		safeName := utils.SafeFileName(name)
		logFilePath := filepath.Join(c.WriteDirectory, safeName, safeName+".log")
		writer = c.setupLoggingFilesAndDirectories(logFilePath)
	}

	logger := hclog.New(&hclog.LoggerOptions{
		Level:      hclog.LevelFromString(c.LogLevel),
		JSONFormat: jsonFormat,
		Output:     writer,
	})
	log.SetOutput(logger.StandardWriter(&hclog.StandardLoggerOptions{InferLevels: false, InferLevelsWithTimestamp: false}))
	c.Logger = logger
}

func (c *Config) setupLoggingFilesAndDirectories(logFilePath string) io.Writer {
	// Create log directory if it doesn't exist
	if _, err := os.Stat(logFilePath); os.IsNotExist(err) {
		_ = os.MkdirAll(filepath.Dir(logFilePath), utils.DirPermissions)
	}

	logFileObj, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0640)

	if err != nil {
		log.Panic(err) // TODO: handle this error better
	}

	writer := io.MultiWriter(logFileObj, os.Stderr)
	return writer
}

// lookupVar finds key in vars by its exact name, then by its lower case form.
// Viper lowercases every key it reads from a config file, so a var a plugin
// names apiToken is stored as apitoken; without the second lookup a plugin
// could never read a var whose name has an upper case letter, and requiring
// one would fail although the config sets it. An exact match comes first,
// because a var set only in the environment keeps the name the plugin
// required.
func lookupVar(vars map[string]interface{}, key string) (interface{}, bool) {
	if val, ok := vars[key]; ok {
		return val, true
	}
	val, ok := vars[strings.ToLower(key)]
	return val, ok
}

// isBlankRequiredVar treats nil and whitespace-only strings as unset.
func isBlankRequiredVar(val interface{}) bool {
	if val == nil {
		return true
	}
	if s, ok := val.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

// cloneVars returns a deep copy of vars, so the Config owns its vars and
// changing them changes neither viper nor another Config.
func cloneVars(vars map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(vars))
	for key, value := range vars {
		out[key] = cloneVar(value)
	}
	return out
}

// cloneVar returns a deep copy of a var. Maps and slices of any type are
// copied, recursively; every other value is returned as it is, since vars
// read from a config file or the environment hold no pointers.
func cloneVar(value interface{}) interface{} {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return value
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneValue(iter.Value(), v.Type().Elem()))
		}
		return out.Interface()
	case reflect.Slice:
		if v.IsNil() {
			return value
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(cloneValue(v.Index(i), v.Type().Elem()))
		}
		return out.Interface()
	}
	return value
}

// cloneValue deep copies one element of a map or slice and returns it as a
// value of the container's element type.
func cloneValue(v reflect.Value, elem reflect.Type) reflect.Value {
	if !v.IsValid() || (v.Kind() == reflect.Interface && v.IsNil()) {
		return reflect.Zero(elem)
	}
	return reflect.ValueOf(cloneVar(v.Interface())).Convert(elem)
}
