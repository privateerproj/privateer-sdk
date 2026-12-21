package harness

import "github.com/privateerproj/privateer-sdk/internal/oci"

// DefaultHubURL is the grc.store hub base URL the SDK uses when no hub URL is
// configured. It is the default of the --hub-url flag.
const DefaultHubURL = oci.DefaultHubURL

// HubURL returns the hub base URL the SDK talks to, with no trailing slash.
// It resolves the URL the same way install, search and outdated do: the
// "hub-url" config key (--hub-url, config.yml, or PVTR_HUB_URL through
// viper), then the PVTR_HUB_URL environment variable read directly, then
// DefaultHubURL.
//
// It lets a tool built on the SDK, such as `pvtr doctor`, report or probe the
// same hub the SDK commands use without keeping its own copy of the default
// or of the precedence rules. It makes no network call.
func HubURL() string {
	return oci.HubURL()
}
