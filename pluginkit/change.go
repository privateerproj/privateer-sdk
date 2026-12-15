// Package pluginkit provides the core plugin kit functionality for building Privateer plugins.
package pluginkit

import (
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/hashicorp/go-hclog"
)

// ApplyFunc is a prepared function to apply a change.
type ApplyFunc func(interface{}) (interface{}, error)

// RevertFunc is a prepared function to revert a change after it has been applied.
type RevertFunc func(interface{}) error

// ChangeManager manages changes that can be applied and reverted during evaluation.
type ChangeManager struct {
	// Changes is a map of change names to Change objects, so that multiple changes can be tracked and reused.
	Changes map[string]*Change `yaml:"changes"`
	// Allowed lets Apply run changes, as Allow does, on a change manager that
	// is not registered with EvaluationOrchestrator.AddChangeManager. A
	// registered one ignores it.
	//
	// Deprecated: Allowed permits changes even when the run has invasive
	// off, and a future major release will stop it from permitting them.
	// Register the change manager with EvaluationOrchestrator.AddChangeManager
	// and set invasive instead. Permitted reports whether Apply will run.
	Allowed bool `yaml:"allowed,omitempty"`
	// permitted is set by the SDK, and only when invasive is on. It is the
	// only gate for a registered change manager; one that is not registered
	// also runs changes when the deprecated Allowed is set. It guards against
	// accidental changes and is not a security boundary: loaders get the
	// config before the manager is attached, and a plugin can change the
	// target without the manager at all.
	permitted bool
	// registered is set by EvaluationOrchestrator.AddChangeManager. A
	// registered change manager ignores the deprecated Allowed.
	registered bool
	// logger is the run's logger. The SDK sets it in Mobilize.
	logger hclog.Logger
	// warned holds the warnings already logged, so each is logged once.
	warned map[string]bool
	// applied holds the changes Apply applied, in the order it applied them, so
	// RevertAll can undo the latest first. It keeps the change itself, not only
	// its name: AddChange can replace the entry in Changes while the earlier
	// change is still applied to the target.
	applied []appliedChange
	// CorruptedState is true if any change has failed to apply or revert, indicating that the system may be in a bad state.
	CorruptedState bool `yaml:"bad-state,omitempty"`
}

// appliedChange is a change Apply applied, under the name it had then.
type appliedChange struct {
	name   string
	change *Change
}

// Change is a struct that contains the data and functions associated with a single change to a target resource.
type Change struct {
	// TargetName is the name or ID of the resource or configuration that is to be changed
	TargetName string `yaml:"target-name"`
	// Description is a human-readable description of the change
	Description string `yaml:"description"`
	// applyFunc is the function that will be executed to make the change
	applyFunc ApplyFunc
	// revertFunc is the function that will be executed to undo the change
	revertFunc RevertFunc
	// TargetObject is an optional representation of the object that is being changed
	TargetObject interface{} `yaml:"target-object,omitempty"`
	// Applied is true if the change was successfully applied at least once
	Applied bool `yaml:"applied,omitempty"`
	// Reverted is true if the change was successfully reverted and not applied again
	Reverted bool `yaml:"reverted,omitempty"`
	// Error is used if any error occurred during the change
	Error error `yaml:"error,omitempty"`
	// CorruptedState is true if something went wrong during apply or revert, indicating that the system may be in a bad state
	CorruptedState bool `yaml:"bad-state,omitempty"`
	// application identifies the last successful apply. A copy of the Change
	// carries the same one, so what was applied once is reverted once.
	application *application
}

// application is one successful apply of a change to its target.
type application struct {
	// tried is the Change whose revert was attempted, and reverted is true once
	// one has succeeded.
	tried    *Change
	reverted bool
}

// allowDeprecated is logged, once per change manager, when Allow is called.
const allowDeprecated = "ChangeManager.Allow and Allowed are deprecated and will stop permitting changes in a future major release; register the change manager with EvaluationOrchestrator.AddChangeManager and set invasive"

// allowApplied is logged, once per change manager, when Apply runs a change
// only because Allowed is set. It differs from allowDeprecated so that a
// plugin calling Allow in main, before Serve, still gets a line out once the
// host shows the plugin's output.
const allowApplied = "change applied only because the deprecated ChangeManager.Allow or Allowed permits it; register the change manager with EvaluationOrchestrator.AddChangeManager and set invasive"

// Allow marks changes as allowed to be applied.
//
// Allow has no effect on a change manager registered with
// EvaluationOrchestrator.AddChangeManager.
//
// Deprecated: Allow permits changes even when the run has invasive off, and
// a future major release will stop it from permitting them. Register the
// change manager with EvaluationOrchestrator.AddChangeManager instead; the
// SDK permits it when the run sets invasive.
func (cm *ChangeManager) Allow() {
	cm.Allowed = true
	cm.warnOnce(allowDeprecated)
}

// Permitted reports whether Apply may run changes now: the SDK permitted
// this change manager for an invasive run, or the deprecated Allow or
// Allowed did on a manager that is not registered, and the target state is
// not corrupted.
func (cm *ChangeManager) Permitted() bool {
	return (cm.permitted || cm.allowedUnregistered()) && !cm.CorruptedState
}

// allowedUnregistered reports whether the deprecated Allowed permits
// changes: it does only on a change manager that is not registered.
func (cm *ChangeManager) allowedUnregistered() bool {
	return cm.Allowed && !cm.registered
}

// permit lets Apply run changes. The SDK calls it only when invasive is on.
func (cm *ChangeManager) permit() {
	cm.permitted = true
	cm.Allowed = true
}

// AddChange adds a change to the change manager, replacing any change of the
// same name. A replaced change that was applied is still reverted by Revert and
// RevertAll, so its RevertFunc must cope with a target that a later change has
// modified or already restored. Adding back a copy of an applied change
// replaces it: the two are reverted once, using the copy.
func (cm *ChangeManager) AddChange(changeName string, change Change) {
	if cm.Changes == nil {
		cm.Changes = make(map[string]*Change)
	}
	cm.Changes[changeName] = &change
}

// AddFunctions sets the apply and revert functions for a change.
func (c *Change) AddFunctions(applyFunc ApplyFunc, revertFunc RevertFunc) {
	c.applyFunc = applyFunc
	c.revertFunc = revertFunc
}

// Apply executes the prepared function for the change.
// It will not apply the change unless the SDK permitted this change manager
// for an invasive run, or the deprecated Allow or Allowed did on a manager
// that is not registered, or if it has already been applied and not
// reverted. It refuses every change once the target state may be corrupted.
func (cm *ChangeManager) Apply(changeName string, targetName string, changeInput any) (success bool, target any) {
	if !cm.permitted {
		if !cm.allowedUnregistered() {
			cm.warnOnce("change refused: the change manager is not registered with AddChangeManager, invasive is off, or Apply ran before Mobilize attached it (for example from a loader); later refusals are not logged", "change", changeName)
			return false, nil
		}
		cm.warnOnce(allowApplied, "change", changeName)
	}
	if cm.CorruptedState {
		cm.warnOnce("change refused: target state may be corrupted; later refusals are not logged", "change", changeName)
		return false, nil
	}
	change, exists := cm.Changes[changeName]
	if !exists {
		return false, nil
	}
	wasApplied := change.Applied && !change.Reverted
	success, target = change.apply(targetName, changeInput)
	if change.CorruptedState {
		cm.CorruptedState = true
	}
	if success && !wasApplied {
		cm.applied = append(cm.applied, appliedChange{name: changeName, change: change})
	}
	return success, target
}

// warnOnce logs msg the first time this manager sees it, so a plugin that
// calls Apply in every step gets one line, not one per step. Once Mobilize
// attaches the run's logger, the line goes there, so it follows the log file
// and JSON logging: at Warn when that logger logs warnings, and otherwise at
// Error, so it still shows at the default level and only --loglevel off
// silences it. Before Mobilize attaches a logger, as from Allow in main or a
// standalone manager, it goes to stderr.
func (cm *ChangeManager) warnOnce(msg string, args ...any) {
	if cm.warned[msg] {
		return
	}
	if cm.warned == nil {
		cm.warned = map[string]bool{}
	}
	cm.warned[msg] = true
	switch {
	case cm.logger == nil:
		stderrLogger().Warn(msg, args...)
	case cm.logger.IsWarn():
		cm.logger.Warn(msg, args...)
	default:
		cm.logger.Error(msg, args...)
	}
}

// stderrLogger returns a Warn level logger on the os.Stderr in place at call
// time. It is built at call time because go-plugin replaces os.Stderr when
// the plugin starts serving. From then on go-plugin copies these lines to the
// user as they are. A line written before Serve, such as from Allow in main,
// is read by the host as a plain stderr line and logged at the level in its
// "[WARN]" prefix, so it shows only when the host's log level includes warn.
func stderrLogger() hclog.Logger {
	return hclog.New(&hclog.LoggerOptions{
		Level:       hclog.Warn,
		Output:      os.Stderr,
		DisableTime: true,
	})
}

// Revert reverts a specific change by name, including any earlier change of
// that name that AddChange replaced after it was applied, the latest first.
//
// A revert that failed can be tried again by clearing the change's Error and
// calling Revert or RevertAll. Only the Change whose revert failed can retry: a
// copy of it, even one added back with its Error cleared, is left as it is.
func (cm *ChangeManager) Revert(changeName string) {
	cm.revert(cm.Changes[changeName])
	for i := len(cm.applied) - 1; i >= 0; i-- {
		if cm.applied[i].name == changeName {
			cm.revert(cm.current(cm.applied[i]))
		}
	}
}

// RevertAll reverts every applied change, the most recently applied first,
// so a change that builds on an earlier one, such as a rule on a branch
// another change created, is undone before the change it builds on. A change
// marked applied without Apply is reverted after those, in name order.
func (cm *ChangeManager) RevertAll() {
	for i := len(cm.applied) - 1; i >= 0; i-- {
		cm.revert(cm.current(cm.applied[i]))
	}
	cm.applied = nil
	for _, name := range slices.Sorted(maps.Keys(cm.Changes)) {
		cm.revert(cm.Changes[name])
	}
}

// current returns the change to revert for an applied one: the entry now in
// Changes when it is a copy of it, which carries any edits the plugin made, and
// otherwise the change that was applied.
func (cm *ChangeManager) current(applied appliedChange) *Change {
	entry := cm.Changes[applied.name]
	if entry != nil && entry.application != nil && entry.application == applied.change.application {
		return entry
	}
	return applied.change
}

// revert reverts change, if there is one, and marks the manager corrupted
// when it fails.
func (cm *ChangeManager) revert(change *Change) {
	if change == nil {
		return
	}
	change.revert(change.TargetObject)
	if change.CorruptedState {
		cm.CorruptedState = true
	}
}

// apply executes the prepared function for the change.
// It will not apply the change if it has already been applied and not reverted.
// It will also not apply the change if it is not allowed.
func (c *Change) apply(targetName string, changeInput any) (success bool, target any) {
	// Take the target name given here before precheck requires one.
	if targetName != "" {
		c.TargetName = targetName
	}
	err := c.precheck()
	// Return error if precheck fails
	if err != nil {
		c.Error = err
		return false, c.TargetObject
	}

	// Do nothing if the change has already been applied and not reverted
	if c.Applied && !c.Reverted {
		return true, c.TargetObject
	}

	c.TargetObject, err = c.applyFunc(changeInput)
	if err != nil {
		c.CorruptedState = true
		c.Error = err
		return false, c.TargetObject
	}
	c.Applied = true
	c.Reverted = false
	c.application = &application{}
	return true, c.TargetObject
}

// revert reverts the change by executing the revert function.
// It does nothing if it has not been applied, or if it is already reverted.
func (c *Change) revert(data interface{}) {
	if !c.Applied || c.Reverted {
		return
	}
	if c.application != nil {
		if c.application.tried == c && c.Error != nil {
			// One Revert call reaches a change twice. Leave the error from the
			// failed attempt as the plugin's RevertFunc returned it.
			return
		}
		if c.application.tried != nil && c.application.tried != c {
			// A copy of this change already tried. Its outcome stands. The
			// change that tried can try again, once its Error is cleared.
			c.Reverted = c.application.reverted
			return
		}
		c.application.tried = c
	}
	err := c.precheck()
	if err != nil {
		// The change is applied and will stay applied, so the target is not as
		// it was found.
		c.Error = err
		c.CorruptedState = true
		return
	}
	err = c.revertFunc(data)
	if err != nil {
		c.Error = err
		c.CorruptedState = true
		return
	}
	c.Reverted = true
	if c.application != nil {
		c.application.reverted = true
	}
}

// precheck verifies that the applyFunc and revertFunc are defined for the change.
// It returns an error if the change is not valid.
func (c *Change) precheck() error {
	if c.applyFunc == nil || c.revertFunc == nil {
		return fmt.Errorf("applyFunc and revertFunc must be defined for a change, but got applyFunc: %v, revertFunc: %v",
			c.applyFunc != nil, c.revertFunc != nil)
	}
	if c.TargetName == "" || c.Description == "" {
		return fmt.Errorf("change must have a TargetName and Description defined, but got TargetName: %v, Description: %v",
			c.TargetName, c.Description)
	}
	if c.Error != nil {
		return fmt.Errorf("change has a previous error and can no longer be applied: %s", c.Error.Error())
	}
	return nil
}
