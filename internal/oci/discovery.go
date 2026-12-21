// Package oci holds the grc.store OCI mechanics shared by `pvtr publish`
// (push a signed plugin index) and `pvtr install` (pull + verify one).
//
// This file is the first, deliberately small member: hub discovery. A user
// configures exactly ONE endpoint — the hub base URL — and the OCI registry
// host is learned from the hub's /.well-known/grc-store-configuration
// document. Nothing in pvtr hardcodes the registry host, mirroring how the
// hub advertises it via HUB_OCI_PUBLIC_URL.
package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	ckhub "github.com/gemaraproj/grc-store-clientkit/hub"
	"github.com/spf13/viper"
)

// DefaultHubURL is the production grc.store hub base, used when no hub URL is
// configured. Override it with the "hub-url" config key — set in config.yml, or
// via the PVTR_HUB_URL environment variable (e.g. http://localhost:8088 against
// the local dev stack, or https://hub.preview.grc.store against preview).
const DefaultHubURL = "https://hub.grc.store"

// hubURLKey is the viper/config.yml key for the hub base URL. It is a first-class
// config option like binaries-path: settable in config.yml and overridable by the
// PVTR_HUB_URL environment variable (viper's PVTR_ prefix + "-"→"_" replacer maps
// the hub-url key onto PVTR_HUB_URL).
const hubURLKey = "hub-url"

// hubURLEnv is the explicit environment variable name. HubURL reads it directly
// as a fallback for callers that resolve the hub URL before viper config has been
// initialized (e.g. unit tests); in a normal CLI run viper.GetString(hubURLKey)
// already honors it via AutomaticEnv.
const hubURLEnv = "PVTR_HUB_URL"

// HubURL returns the configured hub base URL with no trailing slash. Resolution
// precedence: the "hub-url" config key (config.yml or PVTR_HUB_URL env, via
// viper) first, then the PVTR_HUB_URL environment variable read directly (a
// fallback for pre-viper-init callers such as unit tests), then DefaultHubURL.
func HubURL() string {
	base := viper.GetString(hubURLKey)
	if base == "" {
		base = os.Getenv(hubURLEnv)
	}
	if base == "" {
		base = DefaultHubURL
	}
	return strings.TrimRight(strings.TrimSpace(base), "/")
}

// CheckHubURL reports why raw cannot be a hub base URL: it must be an http or
// https URL with a host, and carry no query or fragment, since a request path
// is added to it. The hub URL comes from a flag, a config key or an environment
// variable, and a value such as "hub.grc.store" with no scheme would otherwise
// reach the transport and fail with `unsupported protocol scheme ""`, naming
// neither the setting nor what is wrong with it.
//
// The hub URL can carry a credential (a user:password, or a token in the query
// this check rejects), so no error here quotes the value. They name the setting
// and the problem, and at most the scheme and host of a URL that parsed.
func CheckHubURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		// url.Parse quotes the whole input in its error, so report only its reason.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("hub-url is not a URL: %v", err)
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("hub-url must start with http:// or https://, for example %s", DefaultHubURL)
	case u.Host == "":
		return fmt.Errorf("hub-url has no host, for example %s", DefaultHubURL)
	case u.RawQuery != "" || u.Fragment != "":
		return fmt.Errorf("hub-url for %s://%s must not have a query or fragment: it is the base the SDK adds request paths to", u.Scheme, u.Host)
	}
	return nil
}

// Client issues pvtr's anonymous hub JSON calls: Browse, GetPluginDetails and
// GetCatalogDetails. The well-known discovery document stays owned by
// grc-store-clientkit, which holds the fetch, the registry_url check and the
// per-URL cache — Client never reimplements any of that. Registry only
// delegates there and gives the two failure modes one wording, since every
// pull path needs the registry host the hub advertises.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient builds a discovery client against the configured hub
// (PVTR_HUB_URL, default DefaultHubURL).
func NewClient() *Client {
	return &Client{baseURL: HubURL(), httpClient: &http.Client{Timeout: hubTimeout}}
}

// hubTimeout bounds a single hub JSON API call. One bound serves every call this
// client makes: they are all anonymous GETs returning small documents.
const hubTimeout = 15 * time.Second

// BaseURL returns the hub base URL this client targets.
func (c *Client) BaseURL() string { return c.baseURL }

// Registry resolves the OCI registry host the hub advertises in its well-known
// discovery document, and whether to reach it over plain HTTP. The fetch, the
// registry_url check and the per-URL cache belong to grc-store-clientkit; this
// delegates to it and wraps the two failures, so every caller that pulls from
// the hub's registry reports them identically.
func (c *Client) Registry(ctx context.Context) (host string, plainHTTP bool, err error) {
	if err := CheckHubURL(c.baseURL); err != nil {
		return "", false, err
	}
	remote, err := ckhub.Discover(ctx, c.baseURL)
	if err != nil {
		return "", false, fmt.Errorf("hub discovery: %w", err)
	}
	host, plainHTTP, err = ckhub.Registry(remote)
	if err != nil {
		return "", false, fmt.Errorf("resolving registry host: %w", err)
	}
	return host, plainHTTP, nil
}

// httpStatusError is a non-200 response from the hub. It carries the status so
// callers can map a specific code (e.g. 404 → ErrPluginNotFound). body holds
// a bounded snippet of the response body when one was captured (e.g. from POST
// endpoints that return actionable JSON error codes); it is empty for plain GET
// discovery/browse paths where the body adds nothing useful. Error quotes
// the body, since it is whatever the hub sent and the error is printed to a
// terminal: control characters such as ANSI escapes are shown escaped.
type httpStatusError struct {
	method   string
	endpoint string
	status   int
	body     string // optional: non-empty snippet of the error response body
}

func (e *httpStatusError) Error() string {
	method := e.method
	if method == "" {
		method = http.MethodGet
	}
	if e.body != "" {
		return fmt.Sprintf("%s %s returned status %d: %s", method, e.endpoint, e.status, strconv.Quote(e.body))
	}
	return fmt.Sprintf("%s %s returned status %d", method, e.endpoint, e.status)
}

// maxHubJSONBytes caps the body getJSON reads from a 200 response. The
// documents are a plugin or catalog record or the plugin directory, kilobytes
// to a few megabytes at most, and the hub URL is configurable, so an endpoint
// that never stops would otherwise be buffered until the request timeout.
const maxHubJSONBytes int64 = 8 << 20 // 8 MiB

// getJSON performs an anonymous GET against the hub and decodes a 200 response
// body into out. Every hub call from this package is an anonymous GET (Browse,
// GetPluginDetails). A non-200 yields an *httpStatusError so a caller can
// inspect the code, preserving actionable hub error codes in messages.
func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	if err := CheckHubURL(c.baseURL); err != nil {
		return err
	}
	endpoint := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("building request for %s: %w", endpoint, err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return &httpStatusError{method: http.MethodGet, endpoint: endpoint, status: resp.StatusCode, body: string(bytes.TrimSpace(detail))}
	}
	if out != nil {
		// One byte past the limit shows the body was longer, instead of cutting
		// it short and reporting the JSON error that causes.
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxHubJSONBytes+1))
		if err != nil {
			return fmt.Errorf("reading response from %s: %w", endpoint, err)
		}
		if int64(len(body)) > maxHubJSONBytes {
			return fmt.Errorf("response from %s is larger than the %d byte limit", endpoint, maxHubJSONBytes)
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decoding response from %s: %w", endpoint, err)
		}
	}
	return nil
}
