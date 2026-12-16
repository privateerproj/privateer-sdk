package install

import (
	"fmt"
	"regexp"
	"strings"
)

// validNameSegmentRegex bounds a namespace, plugin id, or binary filename to a safe,
// path-component-valid shape.
var validNameSegmentRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// validVersionRegex bounds a version pin to what a release version can be: it
// starts with a letter or digit and holds only letters, digits and . _ + -, so
// semver (build metadata included), calendar versions and tags like "next" pass,
// and anything with a path separator, another @ or a leading dot does not.
var validVersionRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$`)

// parseCoordinate splits a "<namespace>/<plugin_id>[@<version>]" argument.
// grc.store has no default namespace, so a bare name (no '/') is an error
func parseCoordinate(arg string) (namespace, pluginId, version string, err error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		err = fmt.Errorf("plugin coordinate must not be empty")
		return
	}
	coord, ver, pinned := strings.Cut(arg, "@") // version is optional
	coord = strings.TrimSpace(coord)
	ver = strings.TrimSpace(ver)
	// An "@" with nothing after it is a pin that was not finished. Reading it as
	// "no pin" would install the latest version, which is not what was typed.
	if pinned && ver == "" {
		err = fmt.Errorf("%q has an @ with no version after it — use <namespace>/<plugin_id>@<version>, or leave the @ off for the latest", arg)
		return
	}
	version = normalizeVersion(ver)
	if version != "" && !validVersionRegex.MatchString(version) {
		err = fmt.Errorf("invalid version %q in %q — a version is letters, digits and . _ + -, for example 1.4.0", ver, arg)
		return
	}

	namespace, pluginId, ok := strings.Cut(coord, "/")
	if !ok {
		err = fmt.Errorf("%q is not a grc.store coordinate — use <namespace>/<plugin_id> (e.g. ossf/pvtr-github-repo)", coord)
		return
	}
	err = checkCoordinate(namespace, pluginId)
	return
}

// checkCoordinate applies the rules a grc.store coordinate must meet: the
// namespace and plugin id are each a valid name segment, and the namespace is
// not reserved. parseCoordinate applies them to what the user types, and
// search to the coordinates the hub lists.
func checkCoordinate(namespace, pluginId string) error {
	if !validNameSegmentRegex.MatchString(namespace) {
		return fmt.Errorf("invalid namespace %q", namespace)
	}
	if err := checkReservedNamespace(namespace); err != nil {
		return err
	}
	if !validNameSegmentRegex.MatchString(pluginId) {
		return fmt.Errorf("invalid plugin id %q", pluginId)
	}
	return nil
}

// checkReservedNamespace rejects the namespaces that name shared install
// trees: "local" is where --local installs go and "catalogs" is the
// verified-catalog cache. A hub plugin in either would write into those trees,
// and install's stat-skip would then treat its files as already verified. The
// match ignores case because a case-insensitive filesystem (the macOS default)
// maps Local/ onto local/.
func checkReservedNamespace(namespace string) error {
	if strings.EqualFold(namespace, "local") || strings.EqualFold(namespace, "catalogs") {
		return fmt.Errorf("namespace %q is reserved", namespace)
	}
	return nil
}

// normalizeVersion strips a leading "v" before a digit so "v1.4.0" and "1.4.0"
// resolve identically against the hub and manifest.
func normalizeVersion(v string) string {
	if len(v) >= 2 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

// ValidateCoordinate reports whether arg is a plugin coordinate the installer
// accepts: "<namespace>/<plugin_id>", optionally with "@<version>", where the
// namespace and plugin id are valid name segments, the namespace is not
// reserved, and a version, when given, is not empty and starts with a letter or
// digit and holds only letters, digits and . _ + - (up to 128 characters). It is the check `pvtr install` and the autoinstall preflight run
// before they contact grc.store, so an argument it rejects is refused without
// a network call. The preflight only applies it to plugins missing from
// plugins.json, so an installed local/ plugin still runs. It makes none itself, and does not check that the plugin
// exists. harness.ValidateCoordinate exposes it outside the SDK.
func ValidateCoordinate(arg string) error {
	_, _, _, err := parseCoordinate(arg)
	return err
}
