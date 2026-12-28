package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gemaraproj/grc-store-clientkit/hub"
	"github.com/privateerproj/privateer-sdk/internal/auth"
	"github.com/privateerproj/privateer-sdk/internal/catalog"
	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/revanite-io/grc-store-protocol/apierror"
	"github.com/revanite-io/grc-store-protocol/limits"
	"github.com/revanite-io/grc-store-protocol/pluginspec"
)

// execPublishManifest selects the host-platform binary from the build and runs
// its publish-manifest subcommand, decoding the JSON stdout. The binary is the
// publisher's own freshly-built plugin, so running it to ask "what do you
// publish as?" is safe (unlike install time, where foreign bytes are never
// executed). stderr is captured only to enrich an error — ReadConfig's
// "[ERROR]" log lands there and is not the manifest.
func execPublishManifest(ctx context.Context, bins []oci.PlatformBinary) (pluginkit.PublishManifest, error) {
	var zero pluginkit.PublishManifest
	host, err := oci.HostPlatformBinary(bins)
	if err != nil {
		return zero, fmt.Errorf("selecting a host binary to run: %w", err)
	}
	return install.RunPublishManifest(ctx, host.Path)
}

// parseRegistryOverride splits a --registry value that MUST carry a scheme into
// its host and plain-http flag. Requiring the scheme is what lets publish drop a
// separate --plain-http flag: http:// → plain HTTP (local dev), https:// → TLS.
func parseRegistryOverride(raw string) (host string, plainHTTP bool, err error) {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(raw), "://")
	if !ok {
		return "", false, fmt.Errorf("--registry %q must include a scheme: http://<host> or https://<host>", raw)
	}
	switch scheme {
	case "http":
		plainHTTP = true
	case "https":
		plainHTTP = false
	default:
		return "", false, fmt.Errorf("--registry scheme %q must be http or https", scheme)
	}
	host = strings.TrimRight(rest, "/")
	if host == "" {
		return "", false, fmt.Errorf("--registry %q has no host", raw)
	}
	return host, plainHTTP, nil
}

// uiBase returns the hub's web-UI base: the advertised ui_url when the
// discovery doc carries one (the protocol tells clients to prefer it), else
// derived from the hub's self-reported URL by dropping a leading "hub." label
// (grc.store convention: hub.<env>.grc.store → <env>.grc.store). Best-effort —
// it only points a user at where to claim a namespace.
func uiBase(advertised, hubURL string) string {
	if u := strings.TrimRight(strings.TrimSpace(advertised), "/"); u != "" {
		return u
	}
	if hubURL == "" {
		return ""
	}
	scheme, rest, ok := strings.Cut(hubURL, "://")
	if !ok {
		return hubURL
	}
	rest = strings.TrimPrefix(rest, "hub.")
	return scheme + "://" + rest
}

// evaluatesFromCatalogs builds one evaluates entry per declared catalog
// coordinate: the catalog's assessment-requirement ids intersected with the
// plugin's step keys, sorted. A catalog no step matches is an error: the
// plugin's steps and its catalogs disagree, which must be fixed in code rather
// than published.
func evaluatesFromCatalogs(ctx context.Context, src catalog.Source, coordinates, steps []string) ([]pluginspec.Evaluate, error) {
	out := make([]pluginspec.Evaluate, 0, len(coordinates))
	for _, raw := range coordinates {
		c, err := pluginkit.ParseCatalogCoordinate(raw)
		if err != nil {
			return nil, err
		}
		verified, err := src.Fetch(ctx, c)
		if err != nil {
			return nil, fmt.Errorf("reading declared catalog %s: %w", c, err)
		}
		inCatalog := map[string]bool{}
		for _, ctrl := range verified.Catalog.Controls {
			for _, req := range ctrl.AssessmentRequirements {
				inCatalog[req.Id] = true
			}
		}
		var reqs []string
		for _, s := range steps {
			if inCatalog[s] {
				reqs = append(reqs, s)
			}
		}
		if len(reqs) == 0 {
			return nil, fmt.Errorf("no evaluation step matches any assessment requirement in declared catalog %s", c)
		}
		slices.Sort(reqs)
		out = append(out, pluginspec.Evaluate{Catalog: c.Repository(), CatalogVersion: c.Version, RequirementIDs: reqs})
	}
	return out, nil
}

// syncError turns a failed plugin sync into the error pvtr reports. The plugin
// sync answers specific to staging get a message saying what happened
// to the staged upload and what to do next; any other hub error passes
// through verbatim, since its code (plugin_signer_mismatch, …) is already
// actionable.
func syncError(err error, ans *syncAnswer, coordinate, version string) error {
	ref := coordinate + ":" + version
	// A bearer that was good at the mint can expire during a large push, so the
	// 401 gets the same login hint the mint gives.
	if errors.Is(err, hub.ErrUnauthorized) {
		return fmt.Errorf("hub sync: %w — %s again", err, auth.LoginHint())
	}
	status, code := ans.status, ans.code
	ok := status != 0
	switch {
	case ok && status == http.StatusRequestEntityTooLarge:
		return fmt.Errorf("hub sync: %s is over the hub's plugin version cap (%d MiB and %d blobs, counting each distinct blob once, binaries included), so the hub refused it before copying anything and deleted the staged upload; shrink the build (fewer platforms, stripped binaries) and publish again: %w",
			ref, limits.MaxPluginVersionBytes>>20, limits.MaxPluginVersionBlobs, err)
	case ok && status == http.StatusConflict && code == apierror.PluginVersionImmutable:
		return fmt.Errorf("hub sync: %s is already published with different content, and published versions are immutable; the hub deleted the staged upload. Publish under a new version: %w", ref, err)
	case ok && status == http.StatusServiceUnavailable:
		return fmt.Errorf("hub sync: the hub could not promote %s (it is busy promoting other plugin versions, or the copy was cut off); the staged upload is kept for about 24 hours, so re-run the publish to retry: %w", ref, err)
	case !ok && !errors.Is(err, hub.ErrNoBearer) && !errors.Is(err, context.Canceled):
		// No HTTP answer: a dropped connection or the client timeout. The hub
		// may have been restarted mid-copy; nothing is published until a sync
		// answers 200.
		return fmt.Errorf("hub sync: no answer from the hub for %s; if the promotion was cut off the staged upload is kept for about 24 hours, so re-run the publish to retry: %w", ref, err)
	}
	return fmt.Errorf("hub sync: %w", err)
}

// syncAnswer records the HTTP status and apierror code of the last response
// a hub client received. clientkit's SyncPlugin reports a refusal only as
// text, so publish reads the answer here to say what a sync refusal means.
type syncAnswer struct {
	next   http.RoundTripper
	status int
	code   string
}

// pluginSyncTimeout is the client timeout plugin sync needs: above the hub's
// 6-minute plugin sync write deadline. clientkit v0.3.0's hub.New already
// sets it; publish keeps the floor so a client built elsewhere still waits.
const pluginSyncTimeout = 7 * time.Minute

// watch makes c record its answers in a, and raises c's timeout to
// pluginSyncTimeout.
func (a *syncAnswer) watch(c *hub.Client) {
	cp := *c.HTTP
	cp.Timeout = max(cp.Timeout, pluginSyncTimeout)
	a.next = cp.Transport
	if a.next == nil {
		a.next = http.DefaultTransport
	}
	cp.Transport = a
	c.HTTP = &cp
}

func (a *syncAnswer) RoundTrip(req *http.Request) (*http.Response, error) {
	a.status, a.code = 0, ""
	resp, err := a.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	a.status = resp.StatusCode
	if resp.StatusCode >= 400 {
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if rerr == nil {
			var env apierror.Envelope
			if json.Unmarshal(body, &env) == nil {
				a.code = env.Error
			}
		}
	}
	return resp, nil
}
