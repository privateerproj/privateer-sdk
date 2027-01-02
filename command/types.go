package command

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	hclog "github.com/hashicorp/go-hclog"
	hcplugin "github.com/hashicorp/go-plugin"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configfield"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// PluginError retains an error object and the name of the pack that generated it.
type PluginError struct {
	Plugin string
	Err    error
}

// PluginErrors holds a list of errors and an Error() method
// so it adheres to the standard Error interface.
type PluginErrors struct {
	Errors []PluginError
}

func (e *PluginErrors) Error() string {
	return fmt.Sprintf("Service Pack Errors: %v", e.Errors)
}

// PluginPkg represents a plugin package with its metadata and execution state.
type PluginPkg struct {
	Name          string
	Version       string // requested version; "" means "latest installed"
	Path          string
	ServiceTarget string
	Command       *exec.Cmd
	Result        string

	Installable bool
	Installed   bool
	Requested   bool
	Successful  bool
	Error       error

	entry *manifest.Plugin // manifest entry the binary was resolved from
	// configError marks an invalid config entry (a version pinned in the
	// plugin field) so the run reports the config error, not "not installed".
	configError bool
	// manifestError marks a plugin that could not be resolved because
	// plugins.json could not be read, so the run reports that instead of
	// "not installed" (reinstalling cannot fix a broken manifest).
	manifestError bool
}

// getBinary resolves the on-disk path of the plugin binary from the manifest.
// When Version is set it requires that exact version; otherwise it selects the
// latest installed version. This replaces filesystem-glob discovery so that
// multiple installed versions (each at its own coordinate/version/entrypoint
// path) resolve unambiguously by name+version.
//
// It applies the require-signed-plugins policy, which needs no I/O, so a
// refused plugin fails the run before anything starts. The binary hash runs
// later, in runOne, just before the plugin is exec'd.
func (p *PluginPkg) getBinary() (binaryPath string, err error) {
	binariesPath := config.GetBinariesPath()
	m, err := manifest.Load(binariesPath)
	if err != nil {
		p.manifestError = true
		return "", fmt.Errorf("loading plugin manifest: %w", err)
	}

	var entry *manifest.Plugin
	if p.Version != "" {
		if entry = m.FindVersion(p.Name, p.Version); entry == nil {
			return "", fmt.Errorf("plugin %s@%s is not installed in %s", p.Name, p.Version, binariesPath)
		}
	} else if entry = m.Latest(p.Name); entry == nil {
		return "", fmt.Errorf("plugin %s is not installed in %s", p.Name, binariesPath)
	}
	p.entry = entry
	if err := checkSignedPolicy(entry, config.RequireSignedPlugins()); err != nil {
		return "", err
	}
	return filepath.Join(binariesPath, entry.BinaryPath), nil
}

// ErrPluginVerification marks a plugin that is installed but was refused by the
// execution-time check (binary digest mismatch, or unsigned under
// require-signed-plugins). It is reported as a refusal, not as "not
// installed", so the user sees why the plugin was blocked.
var ErrPluginVerification = errors.New("plugin failed verification")

// What this check can and cannot do: the recorded digest and signer fields are
// read from plugins.json in the same directory as the binary, so it catches
// accidental or out-of-band changes to the binary. It does not stop anyone
// who can write the binaries directory, since they can edit the manifest too.
// Keep that directory writable only by the user running pvtr. "Signed" below
// means "plugins.json says the install was signature-verified", nothing more.

// checkSignedPolicy applies require-signed-plugins to a manifest entry. It
// refuses entries not signature-verified at install (local installs) and
// entries that predate binary-digest recording. It does no I/O.
func checkSignedPolicy(entry *manifest.Plugin, requireSigned bool) error {
	if !requireSigned {
		return nil
	}
	ref := entry.Name + "@" + entry.Version
	if !entry.Signed() {
		return &binaryCheckError{kind: checkRefused, reason: fmt.Sprintf("%s is not signed (installed from a local binary or without verification) and require-signed-plugins is enabled", ref)}
	}
	if entry.BinaryDigest == "" {
		return &binaryCheckError{kind: checkRefused, reason: fmt.Sprintf("%s has no recorded binary digest (installed by an older pvtr); %s to run with require-signed-plugins enabled", ref, reinstallHint(entry))}
	}
	return nil
}

// binaryCheckKind says which part of the execution-time check failed.
type binaryCheckKind int

const (
	// checkRefused: require-signed-plugins refuses the entry.
	checkRefused binaryCheckKind = iota + 1
	// checkMissing: the binary is not on disk.
	checkMissing
	// checkUnreadable: the binary could not be hashed.
	checkUnreadable
)

// binaryCheckError is a failure of the execution-time check other than a
// digest mismatch (digestMismatchError). Callers classify it with errors.As
// on its kind rather than by its text. A refusal or an unreadable binary
// wraps ErrPluginVerification; a missing binary does not, since it is not
// installed rather than refused. Error reads exactly as these errors always
// have.
type binaryCheckError struct {
	kind binaryCheckKind
	// reason is the message without the ErrPluginVerification prefix.
	reason string
}

func (e *binaryCheckError) Error() string {
	if e.kind == checkMissing {
		return e.reason
	}
	return ErrPluginVerification.Error() + ": " + e.reason
}

func (e *binaryCheckError) Unwrap() error {
	if e.kind == checkMissing {
		return nil
	}
	return ErrPluginVerification
}

// verifyBinaryDigest re-hashes the on-disk binary against the digest recorded
// at install, so a binary changed after install is refused rather than run.
// An entry with no recorded digest (older pvtr) has nothing to check against.
func verifyBinaryDigest(entry *manifest.Plugin, binaryPath string) error {
	return checkBinaryDigest(entry, binaryPath, manifest.DigestFile)
}

// checkBinaryDigest is verifyBinaryDigest with the hashing supplied, so pvtr
// verify can hash inside binaries-path while keeping this one comparison.
func checkBinaryDigest(entry *manifest.Plugin, binaryPath string, digest func(string) (string, error)) error {
	if entry.BinaryDigest == "" {
		return nil
	}
	ref := entry.Name + "@" + entry.Version
	got, err := digest(binaryPath)
	if errors.Is(err, fs.ErrNotExist) {
		// A deleted binary is missing, not tampered with: report it as not
		// installed, with the fix, rather than as a refusal.
		return &binaryCheckError{kind: checkMissing, reason: fmt.Sprintf("%s binary is missing at %s; %s", ref, binaryPath, reinstallHint(entry))}
	}
	if err != nil {
		return &binaryCheckError{kind: checkUnreadable, reason: fmt.Sprintf("hashing %s binary: %v", ref, err)}
	}
	if got != entry.BinaryDigest {
		return &digestMismatchError{entry: entry, binaryPath: binaryPath, got: got}
	}
	return nil
}

// digestMismatchError is the error verifyBinaryDigest returns when the binary
// on disk does not match the digest recorded at install. It wraps
// ErrPluginVerification and keeps both digests, so pvtr verify can report
// them from the same check pvtr run makes.
type digestMismatchError struct {
	entry      *manifest.Plugin
	binaryPath string
	got        string
}

func (e *digestMismatchError) Error() string {
	return fmt.Sprintf("%v: %s@%s binary at %s does not match the digest recorded at install (got %s, want %s); it may have been tampered with. Refusing to run: %s (autoinstall will not replace an installed plugin)",
		ErrPluginVerification, e.entry.Name, e.entry.Version, e.binaryPath, e.got, e.entry.BinaryDigest, reinstallHint(e.entry))
}

func (e *digestMismatchError) Unwrap() error { return ErrPluginVerification }

// verifyInstalledBinary runs the full check: policy, then digest. pvtr run,
// list and benchmark call it, and pvtr verify calls checkInstalledBinary, the
// same check with the hashing supplied.
func verifyInstalledBinary(entry *manifest.Plugin, binaryPath string, requireSigned bool) error {
	return checkInstalledBinary(entry, binaryPath, requireSigned, manifest.DigestFile)
}

// checkInstalledBinary is verifyInstalledBinary with the hashing supplied.
func checkInstalledBinary(entry *manifest.Plugin, binaryPath string, requireSigned bool, digest func(string) (string, error)) error {
	if err := checkSignedPolicy(entry, requireSigned); err != nil {
		return err
	}
	return checkBinaryDigest(entry, binaryPath, digest)
}

// VerifyPluginBinaryPath applies require-signed-plugins to a plugin binary
// given by path, as `pvtr benchmark` takes it, and returns the path to exec.
// With the policy off it returns binaryPath unchanged, so a fresh build can
// still be benchmarked. With it on, the path must resolve to a binary recorded
// in plugins.json; that entry must pass the same policy and digest check
// `pvtr run` applies, and the installed path is returned. Hashing and exec'ing
// the installed path, as `pvtr run` does, means a symlink given on the command
// line cannot be swapped to another target between the check and the exec.
func VerifyPluginBinaryPath(binaryPath string) (string, error) {
	if !config.RequireSignedPlugins() {
		return binaryPath, nil
	}
	binariesPath := config.GetBinariesPath()
	m, err := manifest.Load(binariesPath)
	if err != nil {
		return "", fmt.Errorf("loading plugin manifest: %w", err)
	}
	want := canonicalPath(binaryPath)
	for k := range m.Plugins {
		entry := m.Plugins[k]
		installed := filepath.Join(binariesPath, entry.BinaryPath)
		if canonicalPath(installed) == want {
			if err := verifyInstalledBinary(&entry, installed, true); err != nil {
				return "", err
			}
			return installed, nil
		}
	}
	return "", fmt.Errorf("%w: %s is not a plugin installed in %s and require-signed-plugins is enabled; install it by coordinate with `pvtr install` and pass the installed binary", ErrPluginVerification, binaryPath, binariesPath)
}

// canonicalPath resolves p to an absolute path with symlinks evaluated, so two
// spellings of the same file compare equal. It falls back to the cleaned
// absolute path when the file cannot be resolved.
func canonicalPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

// reinstallHint names the command that repairs an entry.
func reinstallHint(entry *manifest.Plugin) string {
	if entry == nil || entry.Coordinate == "" {
		return "reinstall it from its original local binary"
	}
	ref := printableText(entry.Coordinate)
	if v := printableText(entry.Version); v != "" {
		ref += "@" + v
	}
	return fmt.Sprintf("reinstall it with `pvtr install %s%s%s`",
		shellQuote(ref), binariesPathOption(config.GetBinariesPath()), hubURLFlag(oci.HubURL()))
}

func defaultBinariesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".privateer", "bin")
	}
	return filepath.Join(home, ".privateer", "bin")
}

func binariesPathOption(binariesPath string) string {
	clean := printableText(binariesPath)
	if clean == "" {
		return ""
	}
	if filepath.Clean(clean) == filepath.Clean(defaultBinariesPath()) &&
		viper.GetString("config") == "" && viper.GetString("binaries-path") == "" {
		return ""
	}
	return " --binaries-path " + shellQuote(clean)
}

func hubURLFlag(hubURL string) string {
	if hubURL == "" || hubURL == oci.DefaultHubURL {
		return ""
	}
	if printableText(hubURL) != hubURL {
		return " --hub-url <your hub URL>"
	}
	if u, err := url.Parse(hubURL); err == nil &&
		(u.Scheme == "http" || u.Scheme == "https") &&
		u.Hostname() != "" &&
		u.User == nil &&
		(u.EscapedPath() == "" || u.EscapedPath() == "/") &&
		u.RawQuery == "" &&
		!u.ForceQuery &&
		u.Fragment == "" {
		return " --hub-url " + shellQuote(hubURL)
	}
	return " --hub-url <your hub URL>"
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func printableText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

// verifyBeforeExec is the last check before the plugin starts. It applies the
// full check (policy and digest) here, not only at plan time, so it holds for
// an SDK consumer that builds its own PluginPkg and skips getBinary. With
// require-signed-plugins on, a PluginPkg with no manifest entry fails closed:
// there is nothing recorded to check it against. It records a failure on
// p.Error.
func (p *PluginPkg) verifyBeforeExec() error {
	requireSigned := config.RequireSignedPlugins()
	var err error
	switch {
	case p.entry != nil:
		err = verifyInstalledBinary(p.entry, p.Path, requireSigned)
	case requireSigned:
		err = fmt.Errorf("%w: %s at %s has no plugins.json entry to verify against and require-signed-plugins is enabled", ErrPluginVerification, p.Name, p.Path)
	}
	if err != nil {
		p.Error = err
	}
	return err
}

func (p *PluginPkg) queueCmd() {
	p.Command = p.pluginCommand()
}

// pluginCommand builds the command that runs the plugin for its target,
// with subcommand args, if any, before the flags every plugin accepts.
func (p *PluginPkg) pluginCommand(subcommand ...string) *exec.Cmd {
	cmd := exec.Command(p.Path)
	cmd.Args = append(cmd.Args, subcommand...)
	cmd.Args = append(cmd.Args,
		fmt.Sprintf("--config=%s", viper.GetString("config")),
		fmt.Sprintf("--service=%s", p.ServiceTarget),
	)
	// Harness-resolved values go to the plugin through the environment (viper
	// maps each key to PVTR_<KEY>), not as flags: a plugin built on an older SDK
	// fails on a flag it does not register but simply ignores an env var.
	// binaries-path is where the plugin finds the catalogs `pvtr install`
	// cached for it; the rest are run flags the plugin reads when writing
	// results and would otherwise fall back to its own defaults.
	cmd.Env = append(os.Environ(),
		"PVTR_BINARIES_PATH="+config.GetBinariesPath(),
		"PVTR_WRITE_DIRECTORY="+viper.GetString("write-directory"),
		"PVTR_OUTPUT="+viper.GetString("output"),
		"PVTR_WRITE="+strconv.FormatBool(viper.GetBool("write")),
		"PVTR_INCLUDE_PAYLOAD="+strconv.FormatBool(viper.GetBool("include-payload")),
	)
	// Forward an explicitly passed --loglevel flag as PVTR_LOGLEVEL rather than
	// --loglevel: older pvtr releases always pass --loglevel=<default>, so
	// plugin subprocesses ignore forwarded --loglevel flags as top-tier
	// overrides and honor PVTR_LOGLEVEL instead.
	if lvl, ok := configload.ChangedFlagValue("loglevel"); ok {
		if lvl = strings.TrimSpace(lvl); lvl != "" {
			cmd.Env = append(cmd.Env, "PVTR_LOGLEVEL="+lvl)
		}
	}
	return cmd
}

// closeClient logs the plugin result and kills the process.
func (p *PluginPkg) closeClient(serviceName string, client *hcplugin.Client, logger hclog.Logger) {
	if p.Successful {
		logger.Info(fmt.Sprintf("Plugin for %s completed successfully", serviceName))
	} else if p.Error != nil {
		logger.Error(fmt.Sprintf("Error from %s: %s", serviceName, p.Error))
	} else {
		logger.Warn(fmt.Sprintf("Unexpected exit from %s with no error or success", serviceName))
	}
	client.Kill()
}

// NewPluginPkg creates a new PluginPkg for the given plugin name, requested
// version (empty for "latest installed"), and service. It resolves the binary
// from the manifest: on success the package is marked Installed with its Path
// set; on failure Error is recorded and Installed stays false. A name carrying
// an @<version> pin is a config error: the version belongs in the version
// argument, so the package fails with an error that names the field and the fix.
func NewPluginPkg(pluginName, version, serviceName string) *PluginPkg {
	plugin := &PluginPkg{
		Name:          pluginName,
		Version:       version,
		ServiceTarget: serviceName,
	}
	if err := configfield.ValidatePlugin(pluginName); err != nil {
		plugin.Error = err
		plugin.configError = true
		return plugin
	}
	path, err := plugin.getBinary()
	if err != nil {
		plugin.Error = err
	} else {
		plugin.Path = path
		plugin.Installed = true
		plugin.queueCmd()
	}
	return plugin
}
