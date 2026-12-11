package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"

	"github.com/gemaraproj/go-gemara"
	"github.com/gemaraproj/go-gemara/fetcher"
	"github.com/privateerproj/privateer-sdk/utils"
)

// defaultTemplatesRepo is the upstream repo that plugin scaffolding is
// generated from. Package-level var (not const) so tests can point it at a
// local fixture repo instead of cloning over the network, the same pattern
// execCommand below uses.
var defaultTemplatesRepo = "https://github.com/privateerproj/plugin-generator-templates.git"

// PluginConfig holds the validated configuration for plugin generation.
type PluginConfig struct {
	TemplatesDir string
	// TemplatesRef is the branch, tag, or commit SHA to pin the templates
	// clone to. Empty means "whatever is on the default branch right now".
	TemplatesRef string
	// TemplatesCommit is the commit SHA actually checked out, recorded for
	// provenance. Empty when --local-templates was used instead of cloning.
	TemplatesCommit string
	SourcePath      string
	OutputDir       string
	ServiceName     string
	Organization    string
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

	// cfg.TemplatesCommit is only set when we cloned the templates ourselves
	// into a fresh os.MkdirTemp directory (not when --local-templates points
	// at a directory the caller owns), so only that case gets cleaned up here.
	if cfg.TemplatesCommit != "" {
		defer func() {
			if err := os.RemoveAll(cfg.TemplatesDir); err != nil {
				logger.Warn(fmt.Sprintf("failed to clean up temporary templates directory %s: %s", cfg.TemplatesDir, err))
			}
		}()
	}

	return generatePlugin(logger, cfg)
}

// generatePlugin generates a plugin from a catalog file. Returns an exit code
// from the run.go set: TestPass on success, TestFail if some templates failed
// to render but the rest succeeded, InternalError for I/O / fetch / parse
// failures.
func generatePlugin(logger hclog.Logger, cfg PluginConfig) (exitCode int) {
	data := CatalogData{}
	data.ServiceName = cfg.ServiceName
	data.Organization = cfg.Organization

	sourcePath, err := resolveSourcePath(cfg.SourcePath)
	if err != nil {
		logger.Error(fmt.Sprintf("invalid source path: %s", err))
		return InternalError
	}

	if err := data.LoadFiles(context.Background(), &fetcher.URI{}, []string{sourcePath}); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	if err := data.getAssessmentRequirements(); err != nil {
		logger.Error(err.Error())
		return InternalError
	}

	var renderFailures int
	err = filepath.Walk(cfg.TemplatesDir,
		func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				if info.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if genErr := generateFileFromTemplate(data, path, cfg.TemplatesDir, cfg.OutputDir, logger); genErr != nil {
				logger.Error(fmt.Sprintf("Failed while writing in dir '%s': %s", cfg.OutputDir, genErr))
				renderFailures++
			}
			return nil
		},
	)
	if err != nil {
		logger.Error(fmt.Sprintf("error walking through templates directory: %s", err))
		return InternalError
	}

	if err := writeCatalogFile(&data.ControlCatalog, cfg.OutputDir); err != nil {
		logger.Error(fmt.Sprintf("failed to write catalog to file: %s", err))
		return InternalError
	}

	if cfg.TemplatesCommit != "" {
		if err := writeTemplatesProvenance(cfg); err != nil {
			logger.Warn(fmt.Sprintf("plugin generated, but recording templates provenance failed: %s", err))
		}
	}

	if renderFailures > 0 {
		logger.Error(fmt.Sprintf("%d template(s) failed to render", renderFailures))
		return TestFail
	}

	if err := updateGeneratedPluginDependencies(cfg.OutputDir, logger); err != nil {
		logger.Warn(fmt.Sprintf("plugin generated, but updating its dependencies failed: %s; run `go get github.com/privateerproj/privateer-sdk@latest && go mod tidy` in %s", err, cfg.OutputDir))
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

// setupTemplatingEnvironment validates and sets up the environment for plugin
// generation. Returns the same exit codes as GeneratePlugin: BadUsage when
// a required flag is missing, InternalError for I/O failures, TestPass when
// the config is ready.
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

	if viper.GetString("local-templates") != "" {
		cfg.TemplatesDir = viper.GetString("local-templates")
	} else {
		// ReadConfig sets viper's env prefix to PVTR_ with AutomaticEnv, so
		// this already reads PVTR_TEMPLATES_REF (and will read a future
		// bound --templates-ref flag once pvtr registers one) without a
		// second, separate env var namespace.
		cfg.TemplatesRef = viper.GetString("templates-ref")

		templatesDir, commit, err := setupTemplatesDir(cfg.TemplatesRef, logger)
		if err != nil {
			logger.Error(fmt.Sprintf("error setting up templates directory: %s", err))
			return cfg, InternalError
		}
		cfg.TemplatesDir = templatesDir
		cfg.TemplatesCommit = commit
	}

	cfg.OutputDir = viper.GetString("output-dir")
	logger.Trace(fmt.Sprintf("Generated plugin will be stored in this directory: %s", cfg.OutputDir))

	if err := os.MkdirAll(cfg.OutputDir, utils.DirPermissions); err != nil {
		logger.Error(err.Error())
		return cfg, InternalError
	}

	return cfg, TestPass
}

// setupTemplatesDir clones the plugin templates repo into a fresh, unique
// temporary directory and returns that directory along with the resolved
// commit SHA that was checked out, so the caller can record which exact
// templates a plugin was generated from.
//
// A fresh directory from os.MkdirTemp is used instead of a fixed, shared
// path so that another process or user cannot pre-create that path and
// have stale or substituted templates picked up unnoticed; the caller is
// responsible for removing the returned directory once it is done with it.
//
// When ref is empty, the repo's default branch HEAD is checked out -- today
// that is the only shorthand available, since the templates repo has not
// cut a tagged release yet. ref also accepts a branch or tag name, but only
// a full commit SHA actually pins the result: a branch (and the default
// branch HEAD) can move, so only a commit SHA makes the generated plugin's
// scaffold reproducible and auditable later.
func setupTemplatesDir(ref string, logger hclog.Logger) (dir string, commit string, err error) {
	templatesDir, err := os.MkdirTemp("", "privateer-templates-")
	if err != nil {
		return "", "", fmt.Errorf("error creating templates directory: %w", err)
	}

	logger.Trace(fmt.Sprintf("Cloning templates repo to: %s", templatesDir))
	repo, err := git.PlainClone(templatesDir, false, &git.CloneOptions{
		URL:      defaultTemplatesRepo,
		Progress: os.Stdout,
	})
	if err != nil {
		return "", "", fmt.Errorf("error cloning templates repo: %w", err)
	}

	if ref != "" {
		hash, err := resolveTemplatesRef(repo, ref)
		if err != nil {
			return "", "", fmt.Errorf("error resolving templates ref %q: %w", ref, err)
		}
		worktree, err := repo.Worktree()
		if err != nil {
			return "", "", fmt.Errorf("error getting templates worktree: %w", err)
		}
		if err := worktree.Checkout(&git.CheckoutOptions{Hash: *hash}); err != nil {
			return "", "", fmt.Errorf("error checking out templates ref %q: %w", ref, err)
		}
	}

	head, err := repo.Head()
	if err != nil {
		return "", "", fmt.Errorf("error reading templates HEAD: %w", err)
	}
	return templatesDir, head.Hash().String(), nil
}

// resolveTemplatesRef resolves a branch name, tag name, or full commit SHA
// to a commit hash. ref is only treated as a literal commit hash when it is
// a full 40-character hex string and actually names a commit in repo;
// anything else is resolved strictly as a tag or branch. This avoids
// go-git's ResolveRevision matching a short, all-hex tag or branch name as
// a hash prefix instead of the ref it actually names.
func resolveTemplatesRef(repo *git.Repository, ref string) (*plumbing.Hash, error) {
	if isFullCommitSHA(ref) {
		hash := plumbing.NewHash(ref)
		if _, err := repo.CommitObject(hash); err == nil {
			return &hash, nil
		}
	}

	candidates := []plumbing.Revision{
		plumbing.Revision("refs/tags/" + ref),
		plumbing.Revision("refs/remotes/origin/" + ref),
	}
	for _, rev := range candidates {
		if hash, err := repo.ResolveRevision(rev); err == nil {
			return hash, nil
		}
	}
	return nil, fmt.Errorf("could not resolve %q to a commit, tag, or branch", ref)
}

// isFullCommitSHA reports whether ref looks like a full, 40-character
// hexadecimal commit hash. Anything shorter, longer, or non-hex is resolved
// as a tag or branch name instead, so a short or all-hex tag/branch name is
// never mistaken for a commit hash prefix.
func isFullCommitSHA(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	for _, c := range ref {
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// writeTemplatesProvenance records which commit of the templates repo this
// plugin was scaffolded from, so a generated plugin's starting point stays
// reproducible and auditable after the fact. It is informational only;
// nothing reads this file back at runtime.
func writeTemplatesProvenance(cfg PluginConfig) error {
	content := fmt.Sprintf(
		"# Records the exact template source this plugin was generated from.\n"+
			"source: %s\n"+
			"commit: %s\n",
		defaultTemplatesRepo, cfg.TemplatesCommit,
	)
	path := filepath.Join(cfg.OutputDir, ".privateer-templates-version")
	return os.WriteFile(path, []byte(content), 0644)
}

func generateFileFromTemplate(data CatalogData, templatePath, templatesDir, outputDir string, logger hclog.Logger) error {
	templateContent, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("error reading template file %s: %w", templatePath, err)
	}

	// Determine relative path from templates dir so we can preserve subdirs in output
	relativeFilepath, err := filepath.Rel(templatesDir, templatePath)
	if err != nil {
		return fmt.Errorf("error calculating relative path for %s: %w", templatePath, err)
	}

	// If the file is not a template, copy it over with placeholder replacement
	if filepath.Ext(templatePath) != ".tmpl" {
		return copyNonTemplateFile(data, templatePath, relativeFilepath, outputDir)
	}

	tmpl, err := template.New("plugin").Funcs(template.FuncMap{
		"as_text": func(in string) string {
			return strings.TrimSpace(
				strings.ReplaceAll(in, "\n", " "))
		},
		"default": func(in string, out string) string {
			if in != "" {
				return in
			}
			return out
		},
		"snake_case": snakeCase,
	}).Parse(string(templateContent))
	if err != nil {
		return fmt.Errorf("error parsing template file %s: %w", templatePath, err)
	}

	outputPath := filepath.Join(outputDir, strings.TrimSuffix(relativeFilepath, ".tmpl"))

	err = os.MkdirAll(filepath.Dir(outputPath), utils.DirPermissions)
	if err != nil {
		return fmt.Errorf("error creating directories for %s: %w", outputPath, err)
	}

	outputFile, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("error creating output file %s: %w", outputPath, err)
	}

	defer func() {
		err := outputFile.Close()
		if err != nil {
			logger.Error("error closing output file %s: %w", outputPath, err)
		}
	}()

	err = tmpl.Execute(outputFile, data)
	if err != nil {
		return fmt.Errorf("error executing template for file %s: %w", outputPath, err)
	}

	return nil
}

func (c *CatalogData) getAssessmentRequirements() error {
	for _, control := range c.Controls {
		for _, requirement := range control.AssessmentRequirements {
			req := Req{
				Id:   requirement.Id,
				Text: requirement.Text,
			}
			c.Requirements = append(c.Requirements, req)
			// Add applicability categories if unique
			for _, a := range requirement.Applicability {
				if !utils.StringSliceContains(c.ApplicabilityCategories, a) {
					c.ApplicabilityCategories = append(c.ApplicabilityCategories, a)
				}
			}
		}
	}
	if len(c.Requirements) == 0 {
		return errors.New("no requirements retrieved from catalog")
	}
	return nil
}

func writeCatalogFile(catalog *gemara.ControlCatalog, outputDir string) error {
	var b bytes.Buffer
	yamlEncoder := yaml.NewEncoder(&b)
	yamlEncoder.SetIndent(2) // this is the line that sets the indentation
	err := yamlEncoder.Encode(catalog)
	if err != nil {
		return fmt.Errorf("error marshaling YAML: %w", err)
	}

	dirPath := filepath.Join(outputDir, "data", "catalogs")
	id := snakeCase(catalog.Metadata.Id)
	version := snakeCase(catalog.Metadata.Version)
	fileName := fmt.Sprintf("catalog_%s_%s.yaml", id, version)
	filePath := filepath.Join(dirPath, fileName)

	err = os.MkdirAll(dirPath, utils.DirPermissions)
	if err != nil {
		return fmt.Errorf("error creating directories for %s: %w", filePath, err)
	}

	if err := os.WriteFile(filePath, b.Bytes(), 0644); err != nil {
		return fmt.Errorf("error writing YAML file: %w", err)
	}

	return nil
}

func snakeCase(in string) string {
	return strings.TrimSpace(
		strings.ReplaceAll(
			strings.ReplaceAll(in, ".", "_"), "-", "_"))
}

// resolveSourcePath ensures the source path has a URI scheme.
// Bare file paths get resolved to absolute and prefixed with file://;
// all other schemes are passed through for the fetcher to validate.
//
// Absolute resolution matters because url.Parse("file://foo/bar") treats
// "foo" as the host and "/bar" as the path, so a relative input would silently
// reach the fetcher with the leading directory stripped.
func resolveSourcePath(sourcePath string) (string, error) {
	parsed, err := url.Parse(sourcePath)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" {
		abs, err := filepath.Abs(sourcePath)
		if err != nil {
			return "", err
		}
		// Build a well-formed file:// URL across platforms, converting OS-native separators and ensuring file:///C:/path on Windows.
		slashed := filepath.ToSlash(abs)
		if !strings.HasPrefix(slashed, "/") {
			slashed = "/" + slashed
		}
		return "file://" + slashed, nil
	}
	return sourcePath, nil
}

func copyNonTemplateFile(data CatalogData, templatePath, relativeFilepath, outputDir string) error {
	outputPath := filepath.Join(outputDir, relativeFilepath)
	if err := os.MkdirAll(filepath.Dir(outputPath), utils.DirPermissions); err != nil {
		return fmt.Errorf("error creating directories for %s: %w", outputPath, err)
	}

	content, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("error reading source file %s: %w", templatePath, err)
	}

	// Replace placeholders in non-template files
	output := strings.ReplaceAll(string(content), "__SERVICE_NAME__", data.ServiceName)
	output = strings.ReplaceAll(output, "__ORGANIZATION__", data.Organization)

	// Try to preserve file mode from source
	mode := os.FileMode(0644)
	if fi, err := os.Stat(templatePath); err == nil {
		mode = fi.Mode()
	}

	if err := os.WriteFile(outputPath, []byte(output), mode); err != nil {
		return fmt.Errorf("error writing file %s: %w", outputPath, err)
	}

	return nil
}
