package config

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// twoTargets is a config with top-level vars, an ai_* key that NewConfig
// copies into vars, and two targets with their own vars.
const twoTargets = `
ai_model: shared-model
vars:
  org: acme
  owners: [alice, bob]
  limits: {repos: 10}
targets:
  alpha:
    plugin: p
    policy: {catalogs: [c], applicability: [a]}
    vars: {token: alpha-secret, repo: alpha-repo}
  beta:
    plugin: p
    policy: {catalogs: [c], applicability: [a]}
    vars: {repo: beta-repo}
`

// readTwoTargets resets viper and reads twoTargets.
func readTwoTargets(t *testing.T) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(twoTargets)); err != nil {
		t.Fatal(err)
	}
}

// configFor builds the Config for target, as a plugin serving it does.
func configFor(target string, requiredVars ...string) Config {
	viper.Set("service", target)
	return NewConfig(requiredVars)
}

// Building one target's Config must not give another target its vars: not
// its own vars, such as a token, and not vars the environment set for it.
func TestNewConfig_TargetsDoNotShareVars(t *testing.T) {
	readTwoTargets(t)
	t.Setenv("PVTR_TARGETS_ALPHA_VARS_EXTRA", "alpha-only")

	alpha := configFor("alpha")
	if alpha.Vars["token"] != "alpha-secret" || alpha.Vars["extra"] != "alpha-only" {
		t.Fatalf("alpha vars = %v", alpha.Vars)
	}

	beta := configFor("beta", "token")
	for _, key := range []string{"token", "extra"} {
		if v, ok := beta.Vars[key]; ok {
			t.Errorf("beta has alpha's %s = %v", key, v)
		}
	}
	if beta.Vars["repo"] != "beta-repo" || beta.Vars["org"] != "acme" {
		t.Errorf("beta vars = %v", beta.Vars)
	}
	// beta requires token and does not define it.
	if beta.Error == nil || !strings.Contains(beta.Error.Error(), "missing required variables: [token]") {
		t.Errorf("beta error = %v, want token missing", beta.Error)
	}
}

// A Config built earlier keeps its vars when a later one is built.
func TestNewConfig_EarlierConfigKeepsItsVars(t *testing.T) {
	readTwoTargets(t)
	alpha := configFor("alpha")
	before := snapshot(alpha.Vars)

	configFor("beta")
	if after := snapshot(alpha.Vars); after != before {
		t.Errorf("building beta changed alpha's vars:\n got %s\nwant %s", after, before)
	}
}

// NewConfig reads viper's vars and leaves them as they were, whatever it
// adds to the Config's: the target's vars, environment overrides for every
// target and for this one, and inherited ai_* keys.
func TestNewConfig_LeavesViperVarsUnchanged(t *testing.T) {
	readTwoTargets(t)
	t.Setenv("PVTR_VARS_ORG", "from-env")
	t.Setenv("PVTR_VARS_DEBUG", "true")
	t.Setenv("PVTR_TARGETS_ALPHA_VARS_EXTRA", "alpha-only")
	before := snapshot(viper.Get("vars"))

	c := configFor("alpha")
	for key, want := range map[string]interface{}{"org": "from-env", "debug": "true", "extra": "alpha-only", "token": "alpha-secret", "ai_model": "shared-model"} {
		if c.Vars[key] != want {
			t.Errorf("Config var %s = %v, want %v", key, c.Vars[key], want)
		}
	}
	if after := snapshot(viper.Get("vars")); after != before {
		t.Errorf("viper's vars changed:\n got %s\nwant %s", after, before)
	}
	for _, key := range []string{"vars.token", "vars.debug", "vars.extra", "vars.ai_model"} {
		if viper.IsSet(key) {
			t.Errorf("viper now has %s = %v", key, viper.Get(key))
		}
	}
}

// A var set in the environment for one NewConfig is gone from the next once
// the environment no longer sets it.
func TestNewConfig_DoesNotKeepEnvironmentVars(t *testing.T) {
	readTwoTargets(t)
	t.Setenv("PVTR_VARS_DEBUG", "true")
	if first := configFor("alpha"); first.Vars["debug"] != "true" {
		t.Fatalf("first debug = %v", first.Vars["debug"])
	}

	// t.Setenv restores the variable when the test ends, so unsetting it
	// here is undone afterwards.
	if err := os.Unsetenv("PVTR_VARS_DEBUG"); err != nil {
		t.Fatal(err)
	}
	if second := configFor("alpha"); second.Vars["debug"] != nil {
		t.Errorf("second Config still has debug = %v from the earlier environment", second.Vars["debug"])
	}
}

// A plugin that changes its Config's vars, at the top or inside a list or
// map, changes neither viper nor a Config built afterwards.
func TestNewConfig_EditingVarsStaysInTheConfig(t *testing.T) {
	readTwoTargets(t)
	before := snapshot(viper.Get("vars"))
	c := configFor("alpha")

	c.Vars["org"] = "changed"
	c.Vars["added"] = "new"
	c.Vars["owners"].([]interface{})[0] = "mallory"
	c.Vars["limits"].(map[string]interface{})["repos"] = 999

	if after := snapshot(viper.Get("vars")); after != before {
		t.Errorf("editing the Config changed viper's vars:\n got %s\nwant %s", after, before)
	}
	next := configFor("alpha")
	if next.Vars["org"] != "acme" || next.Vars["added"] != nil ||
		next.Vars["owners"].([]interface{})[0] != "alice" || next.Vars["limits"].(map[string]interface{})["repos"] != 10 {
		t.Errorf("a later Config sees the edits: %v", next.Vars)
	}
}

// Without a target, as the pvtr host builds its Config, NewConfig still
// leaves viper's vars alone.
func TestNewConfig_NoTargetLeavesViperVarsUnchanged(t *testing.T) {
	readTwoTargets(t)
	t.Setenv("PVTR_VARS_DEBUG", "true")
	before := snapshot(viper.Get("vars"))
	c := NewConfig(nil)
	if c.Vars["debug"] != "true" || c.Vars["ai_model"] != "shared-model" {
		t.Errorf("Config vars = %v", c.Vars)
	}
	if after := snapshot(viper.Get("vars")); after != before {
		t.Errorf("viper's vars changed:\n got %s\nwant %s", after, before)
	}
}

// snapshot prints a value, nested maps and lists included, with map keys
// sorted, so a later change shows as a different string. It does not use the
// copy functions under test.
func snapshot(v interface{}) string {
	return fmt.Sprintf("%#v", v)
}

// No map or list in a Config's vars is one viper holds, wherever the var
// came from: the top-level vars, the target's vars or an inherited ai_* key.
func TestNewConfig_SharesNoListOrMapWithViper(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(`
ai_model: [primary, fallback]
vars:
  owners: [alice]
  limits: {repos: 10, langs: [go]}
targets:
  alpha:
    plugin: p
    policy: {catalogs: [c], applicability: [a]}
    vars:
      branches: [main, dev]
      rules: {review: {count: 2}}
`)); err != nil {
		t.Fatal(err)
	}
	c := configFor("alpha")
	sources := map[string]interface{}{
		"owners":   viper.Get("vars.owners"),
		"limits":   viper.Get("vars.limits"),
		"branches": viper.Get("targets.alpha.vars.branches"),
		"rules":    viper.Get("targets.alpha.vars.rules"),
		"ai_model": viper.Get("ai_model"),
	}
	for key, source := range sources {
		if source == nil {
			t.Fatalf("viper has no %s", key)
		}
		if !reflect.DeepEqual(c.Vars[key], source) {
			t.Errorf("Config var %s = %v, viper has %v", key, c.Vars[key], source)
		}
		assertNoSharedStorage(t, source, c.Vars[key])
	}
}

func TestCloneVar(t *testing.T) {
	type named map[string]int
	for _, tc := range []struct {
		name string
		val  interface{}
	}{
		{"nil", nil},
		{"string", "s"},
		{"int", 3},
		{"float", 2.5},
		{"bool", true},
		{"map", map[string]interface{}{"a": 1, "b": map[string]interface{}{"c": []interface{}{1, "x"}}}},
		{"map with nil value", map[string]interface{}{"a": nil}},
		{"list", []interface{}{"a", 2, []interface{}{true}, map[string]interface{}{"k": "v"}, nil}},
		{"string slice", []string{"a", "b"}},
		{"int slice", []int{1, 2}},
		{"interface keyed map", map[interface{}]interface{}{"a": []interface{}{1}, 2: "two"}},
		{"named map type", named{"a": 1}},
		{"nil map", map[string]interface{}(nil)},
		{"nil slice", []interface{}(nil)},
		{"empty map", map[string]interface{}{}},
		{"empty slice", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cloneVar(tc.val)
			if !reflect.DeepEqual(got, tc.val) {
				t.Fatalf("cloneVar(%#v) = %#v", tc.val, got)
			}
			if reflect.TypeOf(got) != reflect.TypeOf(tc.val) {
				t.Errorf("type %T, want %T", got, tc.val)
			}
			assertNoSharedStorage(t, tc.val, got)
		})
	}
}

// assertNoSharedStorage checks that no map or non-empty slice in got is the
// same one as in want, at any depth.
func assertNoSharedStorage(t *testing.T, want, got interface{}) {
	t.Helper()
	w, g := reflect.ValueOf(want), reflect.ValueOf(got)
	switch w.Kind() {
	case reflect.Map:
		if w.IsNil() {
			return
		}
		if w.Pointer() == g.Pointer() {
			t.Errorf("map %v is shared, not copied", want)
		}
		iter := w.MapRange()
		for iter.Next() {
			assertNoSharedStorage(t, iter.Value().Interface(), g.MapIndex(iter.Key()).Interface())
		}
	case reflect.Slice:
		if w.IsNil() || w.Len() == 0 {
			return
		}
		if w.Pointer() == g.Pointer() {
			t.Errorf("slice %v is shared, not copied", want)
		}
		for i := range w.Len() {
			assertNoSharedStorage(t, w.Index(i).Interface(), g.Index(i).Interface())
		}
	}
}

func TestCloneVars(t *testing.T) {
	in := map[string]interface{}{"a": []interface{}{1}, "b": map[string]interface{}{"c": 2}}
	out := cloneVars(in)
	out["a"].([]interface{})[0] = 99
	out["b"].(map[string]interface{})["c"] = 99
	out["d"] = "new"
	if in["a"].([]interface{})[0] != 1 || in["b"].(map[string]interface{})["c"] != 2 || len(in) != 2 {
		t.Errorf("editing the copy changed the original: %v", in)
	}
	if got := cloneVars(nil); got == nil || len(got) != 0 {
		t.Errorf("cloneVars(nil) = %#v, want an empty map a Config can add to", got)
	}
}
