package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/go-git/go-git/v5"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/gemaraproj/go-gemara"
	"github.com/gemaraproj/go-gemara/fetcher"
	"github.com/privateerproj/privateer-sdk/utils"
)

// PluginConfig holds the validated configuration for plugin generation.
type PluginConfig struct {
	TemplatesDir string
	SourcePath   string
	OutputDir    string
	ServiceName  string
	Organization string
}

// CatalogData extends gemara.ControlCatalog with additional fields for plugin generation.
type CatalogData struct {
	gemara.ControlCatalog
	ServiceName             string
	Organization            string
	Requirements            []Req
	ApplicabilityCategories []string
	StrippedName            string
}

// Req represents an assessment requirement with an ID and text description.
type Req struct {
	Id   string
	Text string
}

// GeneratePlugin executes the plugin generation flow and returns an
// exit code from the same set used by Run (TestPass, TestFail, InternalError,
// BadUsage). Mirrors Run's shape: classification + logging happen here so the
// CLI just calls os.Exit(GeneratePlugin(logger)).
//
// Deprecated: use harness.GeneratePlugin instead. This will be removed once the
// pvtr CLI migrates to the command/harness import path.
func GeneratePlugin(logger hclog.Logger) (exitCode int) {
	cfg, exitCode := setupTemplatingEnvironment(logger)
	if exitCode != TestPass {
		return exitCode
	}
	if cfg.TemplatesDir == "" {
		// Keep the checkout private to this invocation until it has finished
		// rendering. A different generator can be cloning at the same time.
		dir, err := os.MkdirTemp("", "privateer-templates-")
		if err != nil {
			logger.Error(fmt.Sprintf("creating temporary templates directory: %s", err))
			return InternalError
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				logger.Warn("could not remove temporary templates directory", "path", dir, "error", err)
			}
		}()
		if err := setupTemplatesDir(dir, logger); err != nil {
			logger.Error(fmt.Sprintf("error setting up templates directory: %s", err))
			return InternalError
		}
		cfg.TemplatesDir = dir
	}
	return generatePlugin(logger, cfg)
}

// generatePlugin generates a plugin from a catalog file. Returns an exit code
// from the run.go set: TestPass on success, TestFail when templates cannot be
// rendered or have conflicting destinations, and InternalError for filesystem,
// catalog, or dependency update failures.
func generatePlugin(logger hclog.Logger, cfg PluginConfig) (exitCode int) {
	data := CatalogData{}
	data.ServiceName = cfg.ServiceName
	data.Organization = cfg.Organization

	// Pass cfg.SourcePath directly without file:// wrapping so fetcher.URI
	// opens local paths verbatim without percent-decoding %20/%2520.
	// Bare % in Unix paths still requires go-gemara's Load to skip url.Parse
	// when no URI scheme is present.
	if err := data.LoadFiles(context.Background(), &fetcher.URI{}, []string{cfg.SourcePath}); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	if err := data.validateCatalogIDs(); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	if err := data.getAssessmentRequirements(); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	files, err := planScaffold(cfg.TemplatesDir, &data.ControlCatalog)
	if err != nil {
		logger.Error(err.Error())
		return InternalError
	}
	if err := checkScaffoldPaths(files); err != nil {
		logger.Error(err.Error())
		return TestFail
	}
	var renderFailures int
	for i := range files {
		if err := renderScaffoldFile(&files[i], data); err != nil {
			logger.Error(err.Error())
			if files[i].source == "" {
				return InternalError
			}
			renderFailures++
		}
	}
	if renderFailures > 0 {
		logger.Error(fmt.Sprintf("%d scaffold file(s) failed to render", renderFailures))
		return TestFail
	}
	if err := checkGeneratedGo(files); err != nil {
		logger.Error(err.Error())
		return TestFail
	}
	if err := checkScaffoldDestination(cfg.OutputDir, files); err != nil {
		logger.Error(err.Error())
		return InternalError
	}
	if err := writeScaffold(cfg.OutputDir, files); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	if err := updateGeneratedPluginDependencies(cfg.OutputDir, logger); err != nil {
		logger.Error(fmt.Sprintf("plugin generated, but updating its dependencies failed: %s; run `go get github.com/privateerproj/privateer-sdk@latest && go mod tidy` in %s", err, cfg.OutputDir))
		return InternalError
	}

	return TestPass
}

// execCommand executes a shell command in the specified directory.
// Package-level variable to allow mocking in unit tests.
var execCommand = func(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// updateGeneratedPluginDependencies updates the generated plugin's dependencies
// to the latest privateer-sdk release and runs go mod tidy. If go.mod does not exist
// in outputDir, it safely returns without doing anything.
func updateGeneratedPluginDependencies(outputDir string, logger hclog.Logger) error {
	goModPath := filepath.Join(outputDir, "go.mod")
	if _, err := os.Stat(goModPath); os.IsNotExist(err) {
		return nil
	}

	logger.Trace(fmt.Sprintf("Updating generated plugin dependencies in %s...", outputDir))
	if err := execCommand(outputDir, "go", "get", "github.com/privateerproj/privateer-sdk@latest"); err != nil {
		return fmt.Errorf("failed to get latest privateer-sdk: %w", err)
	}

	if err := execCommand(outputDir, "go", "mod", "tidy"); err != nil {
		return fmt.Errorf("failed to tidy go.mod: %w", err)
	}

	return nil
}

// setupTemplatingEnvironment reads the generator's flags. It returns BadUsage
// when a required flag is missing, or TestPass when the config is ready.
func setupTemplatingEnvironment(logger hclog.Logger) (PluginConfig, int) {
	cfg := PluginConfig{}

	cfg.SourcePath = viper.GetString("source-path")
	if cfg.SourcePath == "" {
		logger.Error("required: --source-path is required to generate a plugin from a control set from local file or URL")
		return cfg, BadUsage
	}

	cfg.ServiceName = viper.GetString("service-name")
	if cfg.ServiceName == "" {
		logger.Error("required: --service-name is required to generate a plugin")
		return cfg, BadUsage
	}

	cfg.Organization = viper.GetString("organization")
	if cfg.Organization == "" {
		logger.Error("required: --organization is required to generate a plugin")
		return cfg, BadUsage
	}

	cfg.TemplatesDir = viper.GetString("local-templates")
	cfg.OutputDir = viper.GetString("output-dir")
	logger.Trace(fmt.Sprintf("Generated plugin will be stored in this directory: %s", cfg.OutputDir))

	return cfg, TestPass
}

func setupTemplatesDir(templatesDir string, logger hclog.Logger) error {
	// Pull latest templates from git
	logger.Trace(fmt.Sprintf("Cloning templates repo to: %s", templatesDir))
	_, err := git.PlainClone(templatesDir, false, &git.CloneOptions{
		URL:      "https://github.com/privateerproj/plugin-generator-templates.git",
		Progress: os.Stdout,
	})
	return err
}

func (c *CatalogData) getAssessmentRequirements() error {
	seen := make(map[string]bool)
	for _, control := range c.Controls {
		for _, requirement := range control.AssessmentRequirements {
			// Add applicability categories if unique
			for _, a := range requirement.Applicability {
				if !utils.StringSliceContains(c.ApplicabilityCategories, a) {
					c.ApplicabilityCategories = append(c.ApplicabilityCategories, a)
				}
			}
			// The template writes one step map entry per requirement id, so a
			// requirement id reused by another control is listed once. A
			// second entry would be a duplicate key, and the plugin would not
			// compile.
			if seen[requirement.Id] {
				continue
			}
			seen[requirement.Id] = true
			c.Requirements = append(c.Requirements, Req{
				Id:   requirement.Id,
				Text: commentSafe(requirement.Text),
			})
		}
	}
	if len(c.Requirements) == 0 {
		return errors.New("no requirements retrieved from catalog")
	}
	return nil
}

// catalogIDPunctuation lists the characters other than letters and digits
// that a catalog id may contain. Published catalogs use ids like
// "CCC.Core.C01.TR01", "OSPS-AC-01.01", "tlp_amber", "Maturity Level 1" and
// "2013 A.11.1.1", and the generator has accepted an id like "acme/my cat"
// since snake_case was added.
const catalogIDPunctuation = ".-_/ "

// validateCatalogIDs rejects catalog ids that the plugin templates cannot
// render safely. The templates write ids into Go string literals, Go line
// comments and YAML without escaping them, so a quote, a backslash or a line
// break in an id would let the catalog add code to the generated plugin. Only
// letters, digits and catalogIDPunctuation pass.
func (c *CatalogData) validateCatalogIDs() error {
	var errs []error
	type fieldID struct{ field, id string }
	seen := make(map[fieldID]bool)
	check := func(field, id string) {
		if isPlainCatalogID(id) || seen[fieldID{field, id}] {
			return
		}
		seen[fieldID{field, id}] = true
		errs = append(errs, fmt.Errorf("catalog %s %q may contain only letters, digits, spaces and %q", field, id, ".-_/"))
	}
	check("metadata.id", c.Metadata.Id)
	for _, control := range c.Controls {
		for _, requirement := range control.AssessmentRequirements {
			check("assessment requirement id", requirement.Id)
			for _, a := range requirement.Applicability {
				check("applicability", a)
			}
		}
	}
	for _, mapping := range c.Imports {
		check("imports reference-id", mapping.ReferenceId)
		for _, entry := range mapping.Entries {
			check("imports entry reference-id", entry.ReferenceId)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("catalog ids are not safe to render into a plugin: %w", errors.Join(errs...))
	}
	return nil
}

func isPlainCatalogID(id string) bool {
	for _, r := range id {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(catalogIDPunctuation, r) {
			return false
		}
	}
	return true
}

// commentSafe keeps text from ending a Go block comment early. The template
// writes requirement text inside /* */, and a "*/" in it, as in the glob
// "**/*.yml", would end the comment and break the generated code.
func commentSafe(text string) string {
	return strings.ReplaceAll(text, "*/", "* /")
}

// snakeCase turns in into a string that can be part of a Go identifier and a
// file name: each character other than a letter, a digit or "_" becomes "_".
// The template builds the suite's variable name from the catalog id with it,
// so a space or a "/" in the id must not reach the generated code.
func snakeCase(in string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, strings.TrimSpace(in))
}
