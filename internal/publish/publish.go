// Package publish is the grc.store producer path: assemble a multi-platform OCI
// plugin index from a GoReleaser dist directory, push it to the plugin's
// staging repository on the hub's registry, keyless-sign it there, and /sync so
// the hub verifies it and promotes it into the served repository. The command
// package owns the `pvtr publish` CLI wiring and calls Publish; the logic and
// its tests live here so command/ stays a thin layer over the internal packages.
package publish

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gemaraproj/grc-store-clientkit/hub"
	"github.com/gemaraproj/grc-store-clientkit/keyless"
	"github.com/privateerproj/privateer-sdk/internal/auth"
	"github.com/privateerproj/privateer-sdk/internal/catalog"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/revanite-io/grc-store-protocol/pluginspec"
	"github.com/revanite-io/grc-store-protocol/spdx"
	"github.com/revanite-io/grc-store-protocol/staging"
)

// Params are the inputs to Publish.
type Params struct {
	// DistDir is the GoReleaser dist directory (artifacts.json + metadata.json).
	DistDir string
	// Registry, when set, is a registry override WITH scheme (http:// or https://)
	// that pushes to a non-hub host anonymously and skips signing + sync — a
	// testing escape hatch. Empty is the real hub publish path.
	Registry string
	// NoSync is a push-only smoke mode: skip signing AND /sync.
	NoSync bool

	// resolveManifest overrides how the plugin's publish manifest is obtained
	// from the resolved build. Nil uses execPublishManifest (select the host
	// binary and run its publish-manifest subcommand); tests inject a stub so
	// they need no real plugin binary for the host platform.
	resolveManifest func(ctx context.Context, bins []oci.PlatformBinary) (pluginkit.PublishManifest, error)
	// catalogs overrides how a declared catalog is read. Nil pulls and verifies
	// it from grc.store (catalog.Fetcher); tests inject a stub.
	catalogs catalog.Source
	// signingIdentity and signIndex override Fulcio identity acquisition and
	// keyless signing in tests so the real-hub push -> sign -> sync path can run
	// without contacting public-good Sigstore.
	signingIdentity func(ctx context.Context, out io.Writer) (string, error)
	signIndex       func(ctx context.Context, idx *oci.AssembledIndex, opts oci.PushOptions, token string) error
}

// ErrOutput marks a failure to write user-facing publish progress or results.
var ErrOutput = errors.New("writing output")

func writeLine(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return fmt.Errorf("%w: %w", ErrOutput, err)
	}
	return nil
}

func recordWriteErr(first *error, err error) {
	if err != nil && *first == nil {
		*first = err
	}
}

// Publish runs the complete producer flow. The plugin coordinate and the
// control-catalog linkage it evaluates are read from the built plugin itself
// (its publish-manifest subcommand), so the data lives in the plugin's source
// and can't be forged at publish time by someone who doesn't own the plugin.
// Progress is written to w; the caller owns flushing w.
func Publish(ctx context.Context, w io.Writer, p Params) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if w == nil {
		w = io.Discard
	}

	// 1. Load the GoReleaser build (darwin universal re-expanded to amd64+arm64).
	version, bins, err := oci.LoadGoReleaserBuild(p.DistDir)
	if err != nil {
		return fmt.Errorf("loading GoReleaser build from %s: %w", p.DistDir, err)
	}

	// 2. Verify every binary is actually a Privateer plugin (carries the
	//    go-plugin handshake marker) BEFORE running or pushing anything — catches
	//    a --dist pointed at the wrong build, or a non-plugin binary. Enforced on
	//    ALL paths incl. --registry: publishing a non-plugin is a mistake
	//    regardless of target, and the scan is cheap.
	if err := oci.ValidatePluginBinaries(bins); err != nil {
		return err
	}

	// 3. Read the publish manifest FROM THE PLUGIN ITSELF: run the host-platform
	//    binary's publish-manifest subcommand for the coordinate + evaluated
	//    catalogs. The plugin is the source of truth — the coordinate lives in its
	//    source and the evaluates linkage in its embedded catalogs — so neither is
	//    a publish-time flag a non-owner could forge.
	resolve := p.resolveManifest
	if resolve == nil {
		resolve = execPublishManifest
	}
	manifest, err := resolve(ctx, bins)
	if err != nil {
		return fmt.Errorf("reading publish manifest from the plugin: %w", err)
	}
	coordinate := strings.TrimSpace(manifest.Coordinate)
	if coordinate == "" {
		return fmt.Errorf("the plugin declared no publish coordinate — the author must set orchestrator.Publisher (coordinate = <publisher>/<plugin-name>)")
	}
	if err := writeLine(w, "Loaded %s version %s (%d platforms)\n", coordinate, version, len(bins)); err != nil {
		return err
	}

	// Convert the plugin-declared evaluates (the public pluginkit type) into the
	// shared protocol type at this boundary. Keeping pluginkit.EvaluatesDeclaration
	// as our own public struct insulates community plugins from grc-store-protocol's
	// v0.x churn; the fields are identical, so this is a straight copy.
	evaluates := make([]pluginspec.Evaluate, len(manifest.Evaluates))
	for i, e := range manifest.Evaluates {
		evaluates[i] = pluginspec.Evaluate{
			Catalog:        e.Catalog,
			CatalogVersion: e.CatalogVersion,
			RequirementIDs: e.RequirementIDs,
		}
	}
	// Catalogs declared by coordinate are linked from the catalog itself: fetch
	// and verify each from grc.store, and keep only the requirement ids the
	// plugin has steps for. A declared catalog the hub cannot serve is fatal —
	// the plugin would be published claiming a catalog nobody can install.
	if len(manifest.Catalogs) > 0 {
		src := p.catalogs
		if src == nil {
			src = catalog.NewFetcher(w, oci.NewClient(), nil)
		}
		declared, err := evaluatesFromCatalogs(ctx, src, manifest.Catalogs, manifest.Steps)
		if err != nil {
			return err
		}
		evaluates = append(evaluates, declared...)
	}

	assembleParams := oci.AssembleParams{
		Coordinate: coordinate,
		Plugin:     coordinate,
		Version:    version,
		License:    strings.TrimSpace(manifest.License),
		Binaries:   bins,
		Evaluates:  evaluates,
	}

	// A --registry override pushes to a non-hub host for testing; it requires an
	// explicit scheme (http:// or https://) so there is no separate --plain-http
	// flag. Parse it up front so a bad value fails before any work.
	var overrideHost string
	var overridePlainHTTP bool
	if p.Registry != "" {
		overrideHost, overridePlainHTTP, err = parseRegistryOverride(p.Registry)
		if err != nil {
			return err
		}
	}

	// SPDX gate: whenever a license is declared, validate and canonicalize it
	// BEFORE assembly so the SIGNED config always carries the canonical form, on
	// every push path (this is grcli's strict check — stricter than the hub, which
	// is lenient on unknown ids — so a typo'd or unknown id fails locally rather
	// than being signed and pushed). "Signed ⇒ canonical" is an invariant; the
	// presence REQUIREMENT, by contrast, is part of the hub contract and is
	// enforced only on the real publish path below.
	if assembleParams.License != "" {
		canonical, err := spdx.Canonicalize(assembleParams.License)
		if err != nil {
			return fmt.Errorf("plugin license %q is not a valid SPDX expression (set orchestrator.License): %w", assembleParams.License, err)
		}
		assembleParams.License = canonical
	}

	// 4. PREFLIGHT: validate the hub's required fields BEFORE any push/sign, so a
	//    malformed index never lands (and orphans signed bytes) in the registry.
	//    --registry is the anonymous smoke path and is exempt (it never syncs, so
	//    the hub contract — including the license REQUIREMENT — doesn't apply; it's
	//    for testing assembly/push only).
	if p.Registry == "" {
		// The empty case gets a clearer message than the SPDX parser would give.
		if assembleParams.License == "" {
			return fmt.Errorf("the plugin declared no license — set orchestrator.License to an SPDX expression (e.g. \"Apache-2.0\")")
		}
		if err := oci.ValidateForPublish(assembleParams); err != nil {
			return fmt.Errorf("plugin is not publishable: %w", err)
		}
	}

	// 5. Assemble the multi-platform OCI index + config/binary blobs.
	idx, err := oci.AssembleIndex(assembleParams)
	if err != nil {
		return fmt.Errorf("assembling index: %w", err)
	}
	if err := writeLine(w, "Assembled index %s (%d child manifests)\n", idx.IndexDigest(), len(idx.Manifests)); err != nil {
		return err
	}

	// The hub's size and count caps, and the installer's cap on a binary, are
	// known before anything leaves this machine. Checked here, a plugin over one
	// fails with its numbers rather than after the push, and leaves nothing in
	// the registry. --registry is exempt like the rest of the hub contract.
	if p.Registry == "" {
		if err := idx.CheckIngestLimits(oci.HubIngestLimits()); err != nil {
			return fmt.Errorf("plugin is not publishable: %w", err)
		}
	}

	// 6. --registry override: push to a non-hub host (a local zot / GHCR) for
	//    testing. That path is anonymous and skips auth + sync — it's the escape
	//    hatch, not the real publish.
	if p.Registry != "" {
		if err := writeLine(w, "Pushing to %s (--registry override; anonymous, no sync)\n", overrideHost); err != nil {
			return err
		}
		digest, perr := oci.Push(ctx, idx, oci.PushOptions{RegistryHost: overrideHost, PlainHTTP: overridePlainHTTP})
		if perr != nil {
			return fmt.Errorf("pushing index: %w", perr)
		}
		return writeLine(w, "Pushed %s:%s\nIndex digest: %s\n", coordinate, version, digest)
	}

	// 7. Real publish: discover the hub's registry + OIDC coordinates, get an
	//    authenticated bearer (login store or PVTR_TOKEN), mint a push-scoped
	//    registry token for the STAGING repository, authenticated push there,
	//    then sync. Only the hub writes the served <ns>/plugins/<id>: sync checks
	//    the staged copy and promotes it. There is no fallback to
	//    the served repository and no discovery check; a hub before the staging
	//    cutover is not supported.
	hubURL := oci.HubURL()
	disco, err := hub.Discover(ctx, hubURL)
	if err != nil {
		return fmt.Errorf("hub discovery: %w", err)
	}
	host, plainHTTP, err := hub.Registry(disco)
	if err != nil {
		return fmt.Errorf("resolving registry host: %w", err)
	}
	ns, pid, ok := oci.SplitCoordinate(coordinate)
	if !ok {
		return fmt.Errorf("invalid coordinate %q: want <namespace>/<plugin_id>", coordinate)
	}

	bearer, err := auth.BearerToken(ctx, disco.OIDCIssuer, disco.OIDCCLIClientID)
	if err != nil {
		return fmt.Errorf("authentication required to publish: %w", err)
	}
	served := hub.PluginRepository(ns, pid)
	stagingRepo, ok := staging.Repository(served)
	if !ok {
		return fmt.Errorf("no staging repository for %q", served)
	}
	client := hub.New(hubURL, bearer)
	regToken, err := client.RegistryToken(ctx, stagingRepo, []string{"pull", "push"})
	if err != nil {
		if errors.Is(err, hub.ErrUnauthorized) {
			return fmt.Errorf("minting registry push token: %w — %s again", err, auth.LoginHint())
		}
		return fmt.Errorf("minting registry push token: %w", err)
	}
	// Fail fast BEFORE push/sign: the hub grants no push (not an error) when the
	// caller doesn't own the namespace, so without this check we'd mint a
	// pull-only token, prompt for a sigstore sign-in, and only then fail at the
	// raw registry push. Detect the denied push from the minted token's scope.
	// A hub from before the staging cutover grants no push on the staging
	// repository either, so the message names both causes.
	if !regToken.GrantsPush() {
		return fmt.Errorf("publishing %s requires push on its staging repository %s, which the hub did not grant: either you do not own namespace %q (create or claim it at %s/%s, or POST %s/v1/orgs, then re-publish), or the hub predates the plugin staging cutover and this pvtr cannot publish to it",
			coordinate, stagingRepo,
			ns, uiBase(disco.UIURL, disco.HubURL), ns, hubURL)
	}

	pushOpts := oci.PushOptions{
		RegistryHost:  host,
		PlainHTTP:     plainHTTP,
		RegistryToken: regToken.Token,
		Staging:       true,
	}

	if err := writeLine(w, "Pushing to %s/%s (hub %s)\n", host, stagingRepo, hubURL); err != nil {
		return err
	}
	digest, err := oci.Push(ctx, idx, pushOpts)
	if err != nil {
		return fmt.Errorf("pushing index to staging repository %s: %w", stagingRepo, err)
	}
	// Once the index is pushed to the registry, record any progress/summary write
	// failure and finish signing + hub sync so a broken stdout does not leave an
	// unsigned, unsynced index behind.
	var writeErr error
	recordWriteErr(&writeErr, writeLine(w, "Pushed %s:%s to %s (index %s)\n", coordinate, version, stagingRepo, digest))

	// --no-sync is a push-only smoke mode: skip signing AND sync, so it needs no
	//  signing identity. (A signed index that isn't synced is useless; signing is
	//  bundled with the sync that ingests it.)
	if p.NoSync {
		recordWriteErr(&writeErr, writeLine(w, "Pushed only (--no-sync): skipped signing + sync. Nothing is published until a sync promotes it; the hub removes an unsynced staged upload after about 24 hours.\n"))
		return writeErr
	}

	// 8. Sign the index against PUBLIC-GOOD Fulcio and attach the bundle as the
	//    index's OCI referrer. The signing identity is a SEPARATE token from the
	//    registry bearer above: Fulcio only trusts public OIDC issuers (GitHub
	//    Actions / the interactive sigstore login), not the grc.store Keycloak.
	//    In CI this is seamless; for a human it is a second browser sign-in.
	signingIdentity := p.signingIdentity
	if signingIdentity == nil {
		signingIdentity = func(ctx context.Context, out io.Writer) (string, error) {
			return keyless.Identity(ctx, keyless.PublicGoodAudience, out)
		}
	}
	signTok, err := signingIdentity(ctx, w)
	if err != nil {
		return fmt.Errorf("acquiring signing identity (public-good Fulcio; distinct from `pvtr login`): %w", err)
	}
	recordWriteErr(&writeErr, writeLine(w, "Signing %s:%s (keyless, public-good Sigstore)...\n", coordinate, version))
	signIndex := p.signIndex
	if signIndex == nil {
		signIndex = oci.SignAndAttach
	}
	if err := signIndex(ctx, idx, pushOpts, signTok); err != nil {
		return fmt.Errorf("signing index: %w", err)
	}

	// Sync names the served repository; the hub derives the staging one, checks
	// the staged copy and copies it into the served repository. Promotion streams
	// every new binary through the hub, so this call can take minutes.
	recordWriteErr(&writeErr, writeLine(w, "Syncing %s:%s to the hub (verifies and promotes from staging; can take a few minutes)...\n", coordinate, version))
	var ans syncAnswer
	ans.watch(client)
	if err := client.SyncPlugin(ctx, ns, pid, version); err != nil {
		return syncError(err, &ans, coordinate, version)
	}
	recordWriteErr(&writeErr, writeLine(w, "Published %s:%s\n", coordinate, version))
	return writeErr
}
