package harness

import "github.com/privateerproj/privateer-sdk/internal/install"

// ValidateCoordinate reports whether arg is a plugin coordinate that
// `pvtr install` and the autoinstall preflight accept:
// "<namespace>/<plugin_id>", optionally with "@<version>". The namespace and
// plugin id must each start with a letter or digit and contain only letters,
// digits, '.', '_' and '-', and the namespace must not be one of the reserved
// "local" or "catalogs" (in any case). A version after the "@" must not be
// empty, must start with a letter or digit and hold only letters, digits and
// '.', '_', '+' and '-', up to 128 characters. The returned error says which
// rule failed.
//
// It runs the same check the installer runs before it contacts grc.store, so
// a tool that inspects a config without installing anything, such as
// `pvtr config validate`, can tell which plugins autoinstall would refuse
// outright. That only matters for a plugin that is not installed: the
// autoinstall preflight skips plugins already in plugins.json, so an installed
// plugin runs even when this check rejects its name, as a local/ install
// does. Check installation first, and call this only for plugins autoinstall
// would have to install. It makes no network call and does not check that the
// plugin is published.
func ValidateCoordinate(arg string) error {
	return install.ValidateCoordinate(arg)
}
