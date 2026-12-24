package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// prune considers only versions of the named plugin from the updated grc.store
// coordinate that were present before the update. Compare the full entries
// against the live manifest under the store lock. A concurrent install can
// replace an entry while keeping its name and version, and a concurrent
// uninstall can remove the new release before pruning begins.
func prune(ctx context.Context, binDir string, snapshot *manifest.Manifest, result *UpdateResult, pins []ConfigPin, dryRun bool) {
	var candidates []manifest.Plugin
	for _, old := range snapshot.Versions(result.Name) {
		if old.Coordinate != result.coordinate || manifest.CompareVersions(old.Version, result.To) >= 0 {
			continue
		}
		if pinsVersion(pins, old.Version) {
			result.Kept = append(result.Kept, old.Version)
			continue
		}
		candidates = append(candidates, old)
	}
	if len(candidates) == 0 {
		return
	}

	check := func(current *manifest.Manifest) error {
		if !dryRun && !recordedRelease(current, result.Name, result.coordinate, result.To) {
			return fmt.Errorf("replacement %s@%s from %s is no longer installed", result.Name, result.To, result.coordinate)
		}
		root, err := openBinariesDir(binDir)
		if err != nil {
			return err
		}
		if root == nil {
			return errors.New("the binaries directory no longer exists")
		}
		defer func() { _ = root.Close() }()

		for _, old := range candidates {
			pruneVersion(current, root, binDir, old, result, dryRun)
		}
		return nil
	}

	var err error
	if dryRun {
		var current *manifest.Manifest
		current, err = manifest.Load(binDir)
		if err == nil {
			err = check(current)
		}
	} else {
		err = manifest.WithWriteLock(ctx, binDir, check)
	}
	if err != nil {
		versions := strings.Join(versionsOf(candidates), ", ")
		result.PruneErrors = append(result.PruneErrors, fmt.Sprintf("%s: %v", versions, err))
	}
}

// Use the same containment, shared-file and manifest-first rules as explicit
// uninstall. The exact snapshot entry must still be present before planning.
func pruneVersion(current *manifest.Manifest, root *os.Root, binDir string, old manifest.Plugin, result *UpdateResult, dryRun bool) {
	entry := current.FindVersion(old.Name, old.Version)
	switch {
	case entry == nil:
		return // another uninstall already removed it
	case *entry != old:
		result.PruneErrors = append(result.PruneErrors, fmt.Sprintf("%s: installed entry changed during the update; kept it", old.Version))
		return
	}

	removals, err := planUninstall(current, root, binDir, old.Name, old.Version, false)
	if err == nil && !dryRun {
		_, err = commitRemovals(current, root, binDir, removals)
	}
	if err != nil {
		result.PruneErrors = append(result.PruneErrors, fmt.Sprintf("%s: %v", old.Version, err))
		return
	}
	result.Pruned = append(result.Pruned, old.Version)
}
