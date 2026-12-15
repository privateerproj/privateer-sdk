// Package configfield validates values of config fields that the run, install
// and list paths must all apply the same way. It is internal so the SDK can
// share one rule between command and internal/install without adding to the
// package's exported API.
package configfield

import (
	"fmt"
	"strings"
)

// ValidatePlugin reports whether a target's plugin field names a plugin without
// pinning a version. Config accepts a version only in the version key, so a
// value with an @<version> suffix is an error that names the field and the fix,
// e.g. `plugin "acme/scanner@1.2.0": put the version in version: 1.2.0`.
// The CLI's name@version form for install and uninstall is a command argument,
// not a config value, and is not affected.
func ValidatePlugin(plugin string) error {
	_, version, found := strings.Cut(plugin, "@")
	if !found {
		return nil
	}
	version = strings.TrimSpace(version)
	if version == "" {
		return fmt.Errorf("plugin %q: remove the trailing @; pin a version with version: <version>", plugin)
	}
	return fmt.Errorf("plugin %q: put the version in version: %s", plugin, withoutLeadingV(version))
}

// withoutLeadingV strips a single leading "v" before a digit (the semver
// convention) so the suggested version matches the bare form the manifest and
// grc.store use. Non-semver values such as a branch name "vnext" are left as
// they are.
func withoutLeadingV(version string) string {
	if len(version) >= 2 && version[0] == 'v' && version[1] >= '0' && version[1] <= '9' {
		return version[1:]
	}
	return version
}
