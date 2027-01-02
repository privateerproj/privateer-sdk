package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/utils"
)

const (
	runLockFilename = ".run.lock"
	runLockRetry    = 50 * time.Millisecond
)

// lockRunOutputs keeps other runs out of the directories this run's plugins
// write to until release is called. Every run writes a target's log and results
// to the same two paths, so without this two runs at once mix their logs, and
// the one that ends last replaces the other's results.
//
// It waits for a run or a benchmark that holds one of the directories, saying
// so on w, until ctx is done, and then returns ctx's error. A directory that cannot be locked,
// for example because its file system has no locks, is reported on w and used
// without one, since the run itself may still work.
func lockRunOutputs(ctx context.Context, w Writer, plugins []*PluginPkg) (release func(), err error) {
	var held []*flock.Flock
	release = func() {
		for _, lock := range held {
			_ = lock.Close()
		}
	}
	// These are the values queueCmd hands each plugin. With an empty
	// write-directory the plugin picks its own, a new one for each run.
	writeDir := viper.GetString("write-directory")
	targets := runOutputTargets(plugins)
	// A plugin told to benchmark writes its report even when write is off.
	writes := viper.GetBool("write") || viper.GetBool("benchmark")
	if !writes || writeDir == "" || len(targets) == 0 {
		return release, nil
	}
	if ctx.Err() != nil {
		return release, ctx.Err()
	}
	dirs, problems := runOutputDirs(writeDir, targets)
	for _, problem := range problems {
		warnUnlockedRun(w, problem)
	}
	for _, dir := range dirs {
		lock, err := lockRunOutput(ctx, w, dir)
		if lock != nil {
			held = append(held, lock)
		}
		if ctx.Err() != nil {
			release()
			return func() {}, ctx.Err()
		}
		if err != nil {
			warnUnlockedRun(w, err)
		}
	}
	return release, nil
}

func warnUnlockedRun(w Writer, err error) {
	_, _ = fmt.Fprintf(w, "Warning: %v; another run writing there at the same time would overwrite these results\n", err)
	_ = w.Flush()
}

// runOutputTargets returns the targets the run is about to evaluate. It returns
// none when a plugin one of them needs is missing or refused: RunContext then
// starts nothing, so the run should neither wait nor create a directory.
func runOutputTargets(plugins []*PluginPkg) []string {
	selected := config.TargetName()
	var targets []string
	for _, plugin := range plugins {
		if !plugin.Requested || (selected != "" && !strings.EqualFold(plugin.ServiceTarget, selected)) {
			continue
		}
		if !plugin.Installed || errors.Is(plugin.Error, command.ErrPluginVerification) {
			return nil
		}
		targets = append(targets, plugin.ServiceTarget)
	}
	return targets
}

// runOutputDirs creates the targets' output directories, as their plugins
// would, and returns each one once, sorted by its real path. Two targets can
// share a directory, for example through a symlink, and locking it twice would
// make the run wait for itself. The order is the same in every run, so two runs
// that share several directories cannot each hold one the other is waiting for.
func runOutputDirs(writeDir string, targets []string) (dirs []string, problems []error) {
	var paths []string
	for _, target := range targets {
		path := filepath.Join(writeDir, utils.SafeFileName(target))
		if err := os.MkdirAll(path, utils.DirPermissions); err != nil {
			problems = append(problems, fmt.Errorf("cannot create %s to lock it: %w", path, err))
			continue
		}
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			real, err = filepath.Abs(real)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("cannot resolve %s to lock it: %w", path, err))
			continue
		}
		paths = append(paths, real)
	}
	slices.Sort(paths)

	// Compare the directories rather than their paths, which can differ in case
	// or Unicode form and still name one directory.
	var seen []os.FileInfo
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			problems = append(problems, fmt.Errorf("cannot resolve %s to lock it: %w", path, err))
			continue
		}
		if slices.ContainsFunc(seen, func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
			continue
		}
		seen = append(seen, info)
		dirs = append(dirs, path)
	}
	return dirs, problems
}

// lockRunOutput locks one output directory, waiting for a run or a benchmark
// that holds it.
func lockRunOutput(ctx context.Context, w io.Writer, dir string) (*flock.Flock, error) {
	lock, err := newOutputLock(filepath.Join(dir, runLockFilename))
	if err != nil {
		return nil, err
	}
	locked, err := lock.TryLock()
	if err == nil && !locked {
		_, _ = fmt.Fprintf(w, "Waiting for another run or benchmark that is writing to %s\n", dir)
		if w, ok := w.(Writer); ok {
			_ = w.Flush()
		}
		_, err = lock.TryLockContext(ctx, runLockRetry)
	}
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("locking %s: %w", dir, err)
	}
	return lock, nil
}
