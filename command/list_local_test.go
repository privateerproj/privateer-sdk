package command

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// `pvtr list --installed` builds its table from getLocalPlugins, so the
// "In Current Config" column is only right if getLocalPlugins marks the
// installed versions that a configured target would run.
func TestGetLocalPlugins_MarksConfiguredPlugins(t *testing.T) {
	dir := t.TempDir()
	viper.Set("binaries-path", dir)
	viper.Set("targets", map[string]any{
		"unpinned": map[string]any{"plugin": "ossf/scanner"},
		"pinned":   map[string]any{"plugin": "acme/checker", "version": "v1.0.0"},
	})
	t.Cleanup(func() {
		viper.Set("binaries-path", "")
		viper.Set("targets", nil)
	})

	m := &manifest.Manifest{}
	for _, p := range []manifest.Plugin{
		{Name: "ossf/scanner", Version: "1.0.0"},
		{Name: "ossf/scanner", Version: "2.0.0"},
		{Name: "acme/checker", Version: "1.0.0"},
		{Name: "acme/checker", Version: "2.0.0"},
		{Name: "local/unused", Version: "local"},
	} {
		p.BinaryPath = filepath.Join(p.Name, p.Version, "bin")
		m.Add(p)
	}
	if err := m.Save(dir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}

	want := map[string]bool{
		"ossf/scanner@1.0.0": false, // an unpinned target runs the latest version only
		"ossf/scanner@2.0.0": true,
		"acme/checker@1.0.0": true, // the pinned version, matched despite the "v" prefix
		"acme/checker@2.0.0": false,
		"local/unused@local": false,
	}
	got := map[string]bool{}
	for _, p := range getLocalPlugins() {
		got[p.Name+"@"+p.Version] = p.Requested
	}
	for key, requested := range want {
		if got[key] != requested {
			t.Errorf("%s: Requested = %t, want %t", key, got[key], requested)
		}
	}
}

func setupMultiVersionManifest(t *testing.T, entries []manifest.Plugin) string {
	t.Helper()
	dir := t.TempDir()
	viper.Set("binaries-path", dir)
	viper.Set("require-signed-plugins", false)
	t.Cleanup(func() {
		viper.Set("binaries-path", "")
		viper.Set("targets", nil)
		viper.Set("require-signed-plugins", false)
	})

	m := &manifest.Manifest{}
	for _, p := range entries {
		if p.BinaryPath == "" {
			p.BinaryPath = filepath.Join(p.Name, p.Version, "tool")
		}
		bin := filepath.Join(dir, p.BinaryPath)
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", bin, err)
		}
		content := []byte("fixture-" + p.Name + "@" + p.Version)
		if err := os.WriteFile(bin, content, 0o755); err != nil {
			t.Fatalf("write %s: %v", bin, err)
		}
		if p.BinaryDigest == "" && p.Signed() {
			p.BinaryDigest = manifest.DigestBytes(content)
		}
		m.Add(p)
	}
	if err := m.Save(dir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}
	return dir
}

func testPluginVersion(p *PluginPkg) string {
	if p.entry != nil && p.entry.Version != "" {
		return p.entry.Version
	}
	return p.Version
}

func renderToString(plugins []*PluginPkg) string {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 1, 1, 1, ' ', 0)
	markRefused(plugins)
	_ = renderPluginDetails(w, plugins)
	_ = w.Flush()
	return buf.String()
}

func TestGetPlugins_MultipleInstalledVersions(t *testing.T) {
	twoVersions := []manifest.Plugin{
		{Name: "demo/tool", Version: "1.0.0"},
		{Name: "demo/tool", Version: "2.0.0"},
	}

	t.Run("no configured targets", func(t *testing.T) {
		setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", nil)

		if got := len(getLocalPlugins()); got != 2 {
			t.Fatalf("getLocalPlugins() returned %d entries, want 2", got)
		}

		plugins := GetPlugins()
		if len(plugins) != 2 {
			t.Fatalf("GetPlugins() returned %d entries, want 2", len(plugins))
		}
		got := map[string]bool{}
		for _, p := range plugins {
			got[p.Name+"@"+testPluginVersion(p)] = p.Requested
		}
		for _, k := range []string{"demo/tool@1.0.0", "demo/tool@2.0.0"} {
			req, ok := got[k]
			if !ok {
				t.Errorf("missing %s in GetPlugins()", k)
			} else if req {
				t.Errorf("%s: Requested = true, want false", k)
			}
		}

		out := renderToString(plugins)
		if !strings.Contains(out, "1.0.0") || !strings.Contains(out, "2.0.0") {
			t.Errorf("expected both 1.0.0 and 2.0.0 in rendered table:\n%s", out)
		}
	})

	t.Run("one pinned target", func(t *testing.T) {
		setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", map[string]any{
			"svc-a": map[string]any{"plugin": "demo/tool", "version": "1.0.0"},
		})

		plugins := GetPlugins()
		if len(plugins) != 2 {
			t.Fatalf("GetPlugins() returned %d entries, want 2", len(plugins))
		}
		got := map[string]bool{}
		for _, p := range plugins {
			got[p.Name+"@"+testPluginVersion(p)] = p.Requested
		}
		if !got["demo/tool@1.0.0"] {
			t.Errorf("expected demo/tool@1.0.0 Requested=true, got %+v", got)
		}
		if req, ok := got["demo/tool@2.0.0"]; !ok || req {
			t.Errorf("expected demo/tool@2.0.0 present with Requested=false, got %+v", got)
		}
	})

	t.Run("one unpinned target", func(t *testing.T) {
		setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", map[string]any{
			"svc-a": map[string]any{"plugin": "demo/tool"},
		})

		plugins := GetPlugins()
		if len(plugins) != 2 {
			t.Fatalf("GetPlugins() returned %d entries, want 2", len(plugins))
		}
		got := map[string]bool{}
		for _, p := range plugins {
			got[p.Name+"@"+testPluginVersion(p)] = p.Requested
		}
		if !got["demo/tool@2.0.0"] {
			t.Errorf("expected latest demo/tool@2.0.0 Requested=true, got %+v", got)
		}
		if req, ok := got["demo/tool@1.0.0"]; !ok || req {
			t.Errorf("expected demo/tool@1.0.0 present with Requested=false, got %+v", got)
		}

		toRun, earlyExit, errMsg := planRun(plugins, "")
		if earlyExit != 0 || errMsg != "" {
			t.Fatalf("planRun failed: exit=%d msg=%q", earlyExit, errMsg)
		}
		if len(toRun) != 1 || toRun[0].ServiceTarget != "svc-a" {
			t.Fatalf("expected exactly 1 execution entry for svc-a, got %d", len(toRun))
		}

		out := renderToString(plugins)
		if !strings.Contains(out, "1.0.0") || !strings.Contains(out, "2.0.0") {
			t.Errorf("expected both 1.0.0 and 2.0.0 in rendered table:\n%s", out)
		}
	})

	t.Run("two targets same pinned version", func(t *testing.T) {
		setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", map[string]any{
			"svc-a": map[string]any{"plugin": "demo/tool", "version": "1.0.0"},
			"svc-b": map[string]any{"plugin": "demo/tool", "version": "1.0.0"},
		})

		plugins := GetPlugins()
		toRun, earlyExit, errMsg := planRun(plugins, "")
		if earlyExit != 0 || errMsg != "" {
			t.Fatalf("planRun failed: exit=%d msg=%q", earlyExit, errMsg)
		}
		if len(toRun) != 2 {
			t.Fatalf("expected 2 execution entries, got %d", len(toRun))
		}
		seenTargets := map[string]bool{}
		for _, p := range toRun {
			seenTargets[p.ServiceTarget] = true
			if p.Command == nil || !slices.Contains(p.Command.Args, "--service="+p.ServiceTarget) {
				t.Errorf("target %q missing --service=%s arg in %v", p.ServiceTarget, p.ServiceTarget, p.Command)
			}
		}
		if !seenTargets["svc-a"] || !seenTargets["svc-b"] {
			t.Errorf("expected both svc-a and svc-b in toRun, got %+v", seenTargets)
		}

		out := renderToString(plugins)
		if n := strings.Count(out, "1.0.0"); n != 1 {
			t.Errorf("expected 1 rendered row for 1.0.0, got %d:\n%s", n, out)
		}
		if n := strings.Count(out, "2.0.0"); n != 1 {
			t.Errorf("expected 1 rendered row for 2.0.0, got %d:\n%s", n, out)
		}
	})

	t.Run("two targets different pinned versions", func(t *testing.T) {
		dir := setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", map[string]any{
			"svc-a": map[string]any{"plugin": "demo/tool", "version": "1.0.0"},
			"svc-b": map[string]any{"plugin": "demo/tool", "version": "2.0.0"},
		})

		plugins := GetPlugins()
		toRun, earlyExit, errMsg := planRun(plugins, "")
		if earlyExit != 0 || errMsg != "" {
			t.Fatalf("planRun failed: exit=%d msg=%q", earlyExit, errMsg)
		}
		if len(toRun) != 2 {
			t.Fatalf("expected 2 execution entries, got %d", len(toRun))
		}
		byTarget := map[string]*PluginPkg{}
		for _, p := range toRun {
			byTarget[p.ServiceTarget] = p
		}
		if byTarget["svc-a"].Version != "1.0.0" || byTarget["svc-a"].Path != filepath.Join(dir, "demo/tool", "1.0.0", "tool") {
			t.Errorf("svc-a mismatch: version=%q path=%q", byTarget["svc-a"].Version, byTarget["svc-a"].Path)
		}
		if byTarget["svc-b"].Version != "2.0.0" || byTarget["svc-b"].Path != filepath.Join(dir, "demo/tool", "2.0.0", "tool") {
			t.Errorf("svc-b mismatch: version=%q path=%q", byTarget["svc-b"].Version, byTarget["svc-b"].Path)
		}
	})

	t.Run("missing pinned version with other installed", func(t *testing.T) {
		setupMultiVersionManifest(t, twoVersions)
		viper.Set("targets", map[string]any{
			"svc-a": map[string]any{"plugin": "demo/tool", "version": "3.0.0"},
		})

		plugins := GetPlugins()
		if len(plugins) != 3 {
			t.Fatalf("GetPlugins() returned %d entries, want 3 (missing 3.0.0 + installed 1.0.0 & 2.0.0)", len(plugins))
		}
		_, earlyExit, _ := planRun(plugins, "")
		if earlyExit != BadUsage {
			t.Errorf("expected BadUsage (%d) for missing 3.0.0, got %d", BadUsage, earlyExit)
		}
	})

	t.Run("local version and refusal status", func(t *testing.T) {
		signed1 := manifest.Plugin{
			Name:           "demo/tool",
			Version:        "1.0.0",
			Coordinate:     "demo/tool",
			IndexDigest:    "sha256:" + strings.Repeat("a", 64),
			SignerIdentity: "keyless:https://token.actions.githubusercontent.com#wf",
		}
		signed2 := manifest.Plugin{
			Name:           "demo/tool",
			Version:        "2.0.0",
			Coordinate:     "demo/tool",
			IndexDigest:    "sha256:" + strings.Repeat("b", 64),
			SignerIdentity: "keyless:https://token.actions.githubusercontent.com#wf",
		}
		localPlugin := manifest.Plugin{
			Name:    "demo/local",
			Version: "local",
		}
		setupMultiVersionManifest(t, []manifest.Plugin{signed1, signed2, localPlugin})
		viper.Set("require-signed-plugins", true)
		viper.Set("targets", nil)

		out := renderToString(GetPlugins())
		if !strings.Contains(out, "1.0.0") || !strings.Contains(out, "2.0.0") {
			t.Errorf("expected both signed versions in output:\n%s", out)
		}
		if !strings.Contains(out, "local") || !strings.Contains(out, "refused") {
			t.Errorf("expected local plugin to appear as refused under require-signed-plugins:\n%s", out)
		}
	})
}
