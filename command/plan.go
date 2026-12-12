package command

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// TargetPlan is one target's plan, as its plugin's plan subcommand printed
// it, or why there is none.
type TargetPlan struct {
	Target string `json:"target"`
	Plugin string `json:"plugin"`
	// Plan is the plugin's plan, also when it says the run would stop.
	Plan *pluginkit.Plan `json:"plan,omitempty"`
	// Error is why no plan could be had from the plugin.
	Error string `json:"error,omitempty"`
}

// planTimeout bounds one plugin's plan subcommand. Planning runs no loader
// or step, so a plugin still busy after this is stuck.
var planTimeout = 2 * time.Minute

// planOne runs the plugin's plan subcommand for its target and reads the
// plan it prints. The binary passes the same check before it runs as for
// pvtr run.
func planOne(pluginPkg *PluginPkg) TargetPlan {
	tp := TargetPlan{Target: pluginPkg.ServiceTarget, Plugin: pluginPkg.Name}
	if err := pluginPkg.verifyBeforeExec(); err != nil {
		tp.Error = fmt.Sprintf("refusing to run its plugin: %s", err)
		return tp
	}
	cmd := pluginPkg.pluginCommand(PlanCommand, "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := runWithin(cmd.Start, cmd.Wait, func() { _ = cmd.Process.Kill() }, planTimeout)

	var plan pluginkit.Plan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil {
		if strings.Contains(stderr.String(), `unknown command "`+PlanCommand+`"`) {
			tp.Error = "its plugin has no plan subcommand; it was built with a privateer-sdk release from before plan, so rebuild it with a newer one"
			return tp
		}
		tp.Error = planFailure(runErr, stderr.String())
		return tp
	}
	// A plugin exits with an error when the run would stop; the plan it
	// printed says why.
	tp.Plan = &plan
	return tp
}

// runWithin starts a process and waits for it, killing it when it runs
// past timeout.
func runWithin(start func() error, wait func() error, kill func(), timeout time.Duration) error {
	if err := start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		kill()
		// The process exits because it was killed; say how, after the timeout.
		waitErr := <-done
		return fmt.Errorf("did not finish within %s, so it was stopped (%v)", timeout, waitErr)
	}
}

// planFailure explains why a plugin printed no plan, from how it exited and
// the end of what it wrote to stderr.
func planFailure(runErr error, stderr string) string {
	reason := "it printed no plan"
	if runErr != nil {
		reason = fmt.Sprintf("its plugin failed: %s", runErr)
	}
	if tail := lastLines(stderr, 3); tail != "" {
		reason += ": " + tail
	}
	return reason
}

// lastLines returns the last n non-empty lines of s, joined with "; ".
func lastLines(s string, n int) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "; ")
}

// PlanTargets plans every target pvtr run would run: the requested
// targets, or only the one config.TargetName names, chosen and checked by
// the same planRun as Run, so a missing plugin stops it the same way. It
// plans as many targets at once as the concurrency setting allows, as Run
// does, and returns their plans in config order.
// The exit code is TestPass when every target has a plan its run would carry
// out, and BadUsage when a run would stop or a plugin gave no plan.
func PlanTargets(logger hclog.Logger, getPlugins func() []*PluginPkg) (plans []TargetPlan, exitCode int) {
	toRun, earlyExit, errMsg := planRun(getPlugins(), config.TargetName())
	switch earlyExit {
	case NoTests:
		logger.Error(fmt.Sprintf("no plugins were requested in config %q: define at least one target with a plugin under 'targets'", viper.ConfigFileUsed()))
		return nil, NoTests
	case BadUsage:
		logger.Error(errMsg)
		return nil, BadUsage
	}
	limit, err := concurrencyLimit()
	if err != nil {
		logger.Error(err.Error())
		return nil, BadUsage
	}
	if limit <= 0 {
		limit = runtime.NumCPU()
	}
	limit = min(limit, max(maxConcurrency, runtime.NumCPU()))

	plans = make([]TargetPlan, len(toRun))
	var g errgroup.Group
	g.SetLimit(limit)
	for i, pluginPkg := range toRun {
		g.Go(func() error {
			plans[i] = planOne(pluginPkg)
			return nil
		})
	}
	_ = g.Wait() // planOne never returns an error; Wait is only the barrier

	exitCode = TestPass
	for _, tp := range plans {
		if tp.Error != "" || (tp.Plan != nil && tp.Plan.Error != "") {
			exitCode = BadUsage
		}
	}
	return plans, exitCode
}

// WriteTargetPlansText writes each target's plan as text, one after
// another, a target with no plan with the reason, and a last line summing
// the requirements of every plan by status.
func WriteTargetPlansText(w io.Writer, plans []TargetPlan) error {
	totals := map[string]int{}
	for i, tp := range plans {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if tp.Plan == nil {
			if _, err := fmt.Fprintf(w, "%s (%s): no plan: %s\n", tp.Target, tp.Plugin, tp.Error); err != nil {
				return err
			}
			continue
		}
		if err := pluginkit.WritePlanText(w, *tp.Plan); err != nil {
			return err
		}
		for _, status := range pluginkit.PlanStatuses {
			totals[status] += tp.Plan.Count(status)
		}
	}
	parts := make([]string, 0, len(pluginkit.PlanStatuses))
	for _, status := range pluginkit.PlanStatuses {
		parts = append(parts, fmt.Sprintf("%d %s", totals[status], strings.ReplaceAll(status, "-", " ")))
	}
	_, err := fmt.Fprintf(w, "\n%s: %s\n", pluralTargets(len(plans)), strings.Join(parts, ", "))
	return err
}

func pluralTargets(n int) string {
	if n == 1 {
		return "1 target"
	}
	return fmt.Sprintf("%d targets", n)
}

// WriteTargetPlansJSON writes the target plans as an indented JSON array,
// for scripts. No targets is an empty array, not null.
func WriteTargetPlansJSON(w io.Writer, plans []TargetPlan) error {
	if plans == nil {
		plans = []TargetPlan{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(plans)
}
