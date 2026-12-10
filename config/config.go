// Package config provides configuration management for Privateer plugins.
package config

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/privateerproj/privateer-sdk/utils"
	"github.com/spf13/viper"
)

const defaultServiceName = "overview"

var allowedOutputTypes = []string{"json", "yaml", "sarif", "gemara"}

var inheritedTopLevelVarKeys = []string{
	"ai_provider",
	"ai_model",
	"ai_api_key",
	"ai_base_url",
	"ai_timeout",
	"ai_max_tokens",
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
	output := strings.ToLower(strings.TrimSpace(viper.GetString("output"))) // defaults to yaml; can be set to json, sarif, or gemara
	includePayload := viper.GetBool("include-payload")                      // defaults to false; payload is omitted unless explicitly requested
	benchmark := viper.GetBool("benchmark")                                 // defaults to false
	benchmarkPayloadOnly := viper.GetBool("benchmark-payload-only")         // defaults to false; loader only, skip steps

	vars := viper.GetStringMap("vars")
	localVars := viper.GetStringMap(fmt.Sprintf("%s.%s.vars", svcKey, serviceName))
	for key, value := range localVars {
		// Overwrite or add local vars onto the global vars
		vars[key] = value
	}
	// AI settings may be declared at the top level so all services inherit them.
	// Copy them into Vars so SDK consumers that only receive config.Config still
	// see the same effective ai_* values at runtime.
	for _, key := range inheritedTopLevelVarKeys {
		if _, exists := vars[key]; exists {
			continue
		}
		if viper.IsSet(key) {
			value := viper.Get(key)
			vars[key] = value
		}
	}

	// Overlay env vars after config vars are assembled so that environment-sourced
	// values take precedence. Keys discovered from the environment are lowercased.
	overlayEnvVars(vars, serviceName, svcKey, requiredVars)

	topLoglevel := viper.GetString("loglevel")
	loglevel := viper.GetString(fmt.Sprintf("%s.%s.loglevel", svcKey, serviceName))
	if loglevel == "" && topLoglevel != "" {
		loglevel = topLoglevel
	} else if loglevel == "" {
		loglevel = "Error"
	}

	writeDir := viper.GetString("write-directory")
	if writeDir == "" {
		writeDir = defaultWritePath()
	}

	topInvasive := viper.GetBool("invasive") // make sure we're actually using this to block changes
	invasive := viper.GetBool(fmt.Sprintf("%s.%s.invasive", svcKey, serviceName))
	if !invasive && topInvasive {
		invasive = topInvasive
	}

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
		}
		errs = append(errs, errors.New(msg))
	}

	var missingVars []string
	for _, key := range requiredVars {
		if _, ok := vars[key]; !ok {
			missingVars = append(missingVars, key)
		}
	}
	if len(missingVars) > 0 {
		errs = append(errs, fmt.Errorf("missing required variables: %v", missingVars))
	}

	if output == "" {
		output = "yaml"
	} else if ok := slices.Contains(allowedOutputTypes, output); !ok {
		errs = append(errs, errors.New("bad output type, allowed output types are json, yaml, sarif, or gemara"))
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
	config.SetupLogging(serviceName, output == "json")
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

func sanitizeVars(vars map[string]interface{}) map[string]interface{} {
	sanitizedVars := make(map[string]interface{}, len(vars))
	for key, value := range vars {
		sanitizedVars[key] = sanitizeValue(key, value)
	}
	return sanitizedVars
}

// sanitizeValue redacts values under sensitive keys and recurses into nested
// maps and slices, so secrets such as {github: {token: ...}} are redacted at
// any depth instead of only at the top level of the vars map.
func sanitizeValue(key string, value interface{}) interface{} {
	if isSensitiveKey(key) {
		return "REDACTED"
	}
	switch typed := value.(type) {
	case map[string]interface{}:
		return sanitizeVars(typed)
	case []interface{}:
		sanitized := make([]interface{}, len(typed))
		for i, elem := range typed {
			sanitized[i] = sanitizeValue(key, elem)
		}
		return sanitized
	default:
		return value
	}
}

func isSensitiveKey(key string) bool {
	sensitivePatterns := []string{"token", "auth", "password", "secret", "apikey", "api_key"}
	lower := strings.ToLower(key)
	for _, pattern := range sensitivePatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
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
	var logFilePath string
	logFile := name + ".log"
	if name == defaultServiceName {
		// if this is not a plugin, do not nest within a directory
		logFilePath = path.Join(c.WriteDirectory, logFile)
	} else {
		// otherwise, nest within a directory with the same name as the plugin
		logFilePath = path.Join(c.WriteDirectory, name, logFile)
	}

	writer := io.Writer(os.Stderr)
	var logFileErr error
	if c.Write && name != defaultServiceName {
		writer, logFileErr = c.setupLoggingFilesAndDirectories(logFilePath)
	}

	logger := hclog.New(&hclog.LoggerOptions{
		Level:      hclog.LevelFromString(c.LogLevel),
		JSONFormat: jsonFormat,
		Output:     writer,
	})
	log.SetOutput(logger.StandardWriter(&hclog.StandardLoggerOptions{InferLevels: false, InferLevelsWithTimestamp: false}))
	c.Logger = logger

	if logFileErr != nil {
		// Log at Error so the fallback shows at the default log level. Also
		// record it on the config: results are written to the same directory,
		// so Mobilize fails on config.Error before running any evaluation
		// rather than failing at write time after all of them have run.
		logger.Error("could not write the log file, logging to stderr only", "path", logFilePath, "error", logFileErr)
		c.Error = errors.Join(c.Error, fmt.Errorf("cannot write to %s (set write: false to run without writing results): %w", path.Dir(logFilePath), logFileErr))
	}
}

// setupLoggingFilesAndDirectories returns a writer to both the log file and
// stderr. If the log file can't be created or opened, for example because the
// write directory isn't writable, it returns stderr alone and the error, so
// the plugin keeps running and logging instead of panicking.
func (c *Config) setupLoggingFilesAndDirectories(logFilePath string) (io.Writer, error) {
	if err := os.MkdirAll(path.Dir(logFilePath), utils.DirPermissions); err != nil {
		return os.Stderr, fmt.Errorf("creating log directory: %w", err)
	}

	logFileObj, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0640)
	if err != nil {
		return os.Stderr, fmt.Errorf("opening log file: %w", err)
	}

	return io.MultiWriter(logFileObj, os.Stderr), nil
}
