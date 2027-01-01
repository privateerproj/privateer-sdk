package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// verifyPlugin describes one installed entry for setupVerifyDir: content is
// written as its binary unless skipBinary is set, and recorded as its digest
// unless noDigest is set.
type verifyPlugin struct {
	name, version string
	content       []byte
	signed        bool
	noDigest      bool
	skipBinary    bool
	binaryPath    string // defaults to name/version/bin
}

// setupVerifyDir writes the plugins to a temp binaries-path with a manifest
// and returns the directory.
func setupVerifyDir(t *testing.T, plugins ...verifyPlugin) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	m := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
	for _, p := range plugins {
		rel := p.binaryPath
		if rel == "" {
			rel = filepath.Join(p.name, p.version, "bin")
		}
		entry := manifest.Plugin{Name: p.name, Version: p.version, BinaryPath: rel}
		if p.signed {
			entry.Coordinate = p.name
			entry.IndexDigest = "sha256:index"
			entry.SignerIdentity = "keyless:test"
		}
		if !p.noDigest {
			entry.BinaryDigest = manifest.DigestBytes(p.content)
		}
		if !p.skipBinary && filepath.IsLocal(rel) {
			full := filepath.Join(binDir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(full, p.content, 0o755); err != nil {
				t.Fatalf("write binary: %v", err)
			}
		}
		m.Add(entry)
	}
	if err := m.Save(binDir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}
	return binDir
}

func runVerifyJSON(t *testing.T, opts VerifyOptions) ([]VerifyResult, error) {
	t.Helper()
	opts.JSON = true
	var buf bytes.Buffer
	err := VerifyInstalledPlugins(&buf, opts)
	var results []VerifyResult
	if buf.Len() > 0 {
		if jerr := json.Unmarshal(buf.Bytes(), &results); jerr != nil {
			t.Fatalf("invalid JSON: %v\n%s", jerr, buf.String())
		}
	}
	return results, err
}

func runVerifyText(t *testing.T, opts VerifyOptions) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 1, 1, 2, ' ', 0)
	err := VerifyInstalledPlugins(tw, opts)
	_ = tw.Flush()
	return buf.String(), err
}

func verifyByKey(results []VerifyResult) map[string]VerifyResult {
	out := make(map[string]VerifyResult, len(results))
	for _, r := range results {
		out[r.Name+"@"+r.Version] = r
	}
	return out
}

func TestVerify_AllVerified(t *testing.T) {
	setupVerifyDir(t,
		verifyPlugin{name: "acme/b", version: "1.0.0", content: []byte("b"), signed: true},
		verifyPlugin{name: "acme/a", version: "2.0.0", content: []byte("a2"), signed: true},
		verifyPlugin{name: "acme/a", version: "1.0.0", content: []byte("a1"), signed: true},
	)

	results, err := runVerifyJSON(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	var keys []string
	for _, r := range results {
		keys = append(keys, r.Name+"@"+r.Version)
		if r.Status != VerifyStatusVerified || !r.Signed || r.ActualDigest != r.RecordedDigest || r.Message != "" {
			t.Errorf("unexpected result: %+v", r)
		}
	}
	if strings.Join(keys, ",") != "acme/a@1.0.0,acme/a@2.0.0,acme/b@1.0.0" {
		t.Errorf("results not sorted: %v", keys)
	}

	out, err := runVerifyText(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	for _, want := range []string{
		"PLUGIN  VERSION  SIGNED  STATUS",
		"acme/a  1.0.0    yes     verified",
		"3 checked: 3 verified, 0 failed. Unsigned plugins are allowed; set require-signed-plugins to refuse them.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestVerify_ModifiedBinary(t *testing.T) {
	binDir := setupVerifyDir(t, verifyPlugin{name: "acme/a", version: "1.0.0", content: []byte("original"), signed: true})
	if err := os.WriteFile(filepath.Join(binDir, "acme/a/1.0.0/bin"), []byte("swapped"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}

	results, err := runVerifyJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "acme/a@1.0.0") {
		t.Fatalf("expected ErrVerifyFailed naming acme/a@1.0.0, got %v", err)
	}
	r := results[0]
	if r.Status != VerifyStatusModified || r.ActualDigest != manifest.DigestBytes([]byte("swapped")) || r.RecordedDigest != manifest.DigestBytes([]byte("original")) {
		t.Errorf("unexpected result: %+v", r)
	}
	if !strings.Contains(r.Message, "may have been tampered with") || !strings.Contains(r.Message, "pvtr install acme/a@1.0.0") {
		t.Errorf("expected tamper advice with the reinstall command, got %q", r.Message)
	}
}

func TestVerify_MissingBinaryAndDirectory(t *testing.T) {
	binDir := setupVerifyDir(t,
		verifyPlugin{name: "acme/gone", version: "1.0.0", content: []byte("x"), signed: true, skipBinary: true},
		verifyPlugin{name: "acme/dir", version: "1.0.0", content: []byte("x"), signed: true, skipBinary: true},
	)
	if err := os.MkdirAll(filepath.Join(binDir, "acme/dir/1.0.0/bin"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	results, err := runVerifyJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed, got %v", err)
	}
	got := verifyByKey(results)
	if r := got["acme/gone@1.0.0"]; r.Status != VerifyStatusMissing || !strings.Contains(r.Message, "is missing") {
		t.Errorf("gone: %+v", r)
	}
	if r := got["acme/dir@1.0.0"]; r.Status != VerifyStatusError || !strings.Contains(r.Message, "is a directory") {
		t.Errorf("dir: %+v", r)
	}
}

func TestVerify_UnrecordedDigest(t *testing.T) {
	setupVerifyDir(t, verifyPlugin{name: "acme/old", version: "1.0.0", content: []byte("x"), signed: true, noDigest: true})

	t.Run("allowed by default", func(t *testing.T) {
		results, err := runVerifyJSON(t, VerifyOptions{})
		if err != nil {
			t.Fatalf("an unrecorded digest should not fail by default, got %v", err)
		}
		if results[0].Status != VerifyStatusUnrecorded || !strings.Contains(results[0].Message, "older pvtr") {
			t.Errorf("unexpected result: %+v", results[0])
		}
		out, _ := runVerifyText(t, VerifyOptions{})
		if !strings.Contains(out, "1 checked: 0 verified, 1 unrecorded, 0 failed.") {
			t.Errorf("unexpected summary:\n%s", out)
		}
	})

	t.Run("refused under require-signed-plugins", func(t *testing.T) {
		viper.Set("require-signed-plugins", true)
		t.Cleanup(func() { viper.Set("require-signed-plugins", false) })
		results, err := runVerifyJSON(t, VerifyOptions{})
		if !errors.Is(err, ErrVerifyFailed) || results[0].Status != VerifyStatusRefused {
			t.Errorf("expected a refusal, got %v %+v", err, results)
		}
	})
}

func TestVerify_RequireSignedPlugins(t *testing.T) {
	setupVerifyDir(t,
		verifyPlugin{name: "local/mine", version: "local", content: []byte("l")},
		verifyPlugin{name: "acme/a", version: "1.0.0", content: []byte("a"), signed: true},
	)

	results, err := runVerifyJSON(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("an unsigned install with a matching digest passes by default, got %v", err)
	}
	if r := verifyByKey(results)["local/mine@local"]; r.Status != VerifyStatusVerified || r.Signed {
		t.Errorf("local/mine: %+v", r)
	}

	viper.Set("require-signed-plugins", true)
	results, err = runVerifyJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed, got %v", err)
	}
	got := verifyByKey(results)
	if r := got["local/mine@local"]; r.Status != VerifyStatusRefused || !strings.Contains(r.Message, "is not signed") ||
		strings.HasPrefix(r.Message, ErrPluginVerification.Error()) {
		t.Errorf("local/mine: %+v", r)
	}
	if got["acme/a@1.0.0"].Status != VerifyStatusVerified {
		t.Errorf("acme/a: %+v", got["acme/a@1.0.0"])
	}
	out, _ := runVerifyText(t, VerifyOptions{})
	if strings.Contains(out, "Unsigned plugins are allowed") {
		t.Errorf("the policy hint should not show when the policy is on:\n%s", out)
	}
}

func TestVerify_BinaryPathOutsideBinariesPath(t *testing.T) {
	t.Run("missing non-local path reports missing", func(t *testing.T) {
		setupVerifyDir(t, verifyPlugin{name: "acme/a", version: "1.0.0", content: []byte("a"), signed: true, binaryPath: "../elsewhere/bin"})
		results, err := runVerifyJSON(t, VerifyOptions{})
		if !errors.Is(err, ErrVerifyFailed) {
			t.Fatalf("expected ErrVerifyFailed, got %v", err)
		}
		if r := results[0]; r.Status != VerifyStatusMissing || r.ActualDigest != "" {
			t.Errorf("expected VerifyStatusMissing without digest, got %+v", r)
		}
	})

	t.Run("existing non-local path is hashed and verified or reported modified", func(t *testing.T) {
		parent := t.TempDir()
		binDir := filepath.Join(parent, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		outside := filepath.Join(parent, "outside-bin")
		content := []byte("plugin")
		if err := os.WriteFile(outside, content, 0o755); err != nil {
			t.Fatalf("write: %v", err)
		}
		t.Cleanup(viper.Reset)
		viper.Reset()
		viper.Set("binaries-path", binDir)
		viper.Set("require-signed-plugins", false)
		m := &manifest.Manifest{}
		m.Add(manifest.Plugin{
			Name:           "acme/a",
			Version:        "1.0.0",
			Coordinate:     "acme/a",
			BinaryPath:     "../outside-bin",
			IndexDigest:    "sha256:index",
			SignerIdentity: "keyless:test",
			BinaryDigest:   manifest.DigestBytes(content),
		})
		if err := m.Save(binDir); err != nil {
			t.Fatalf("save manifest: %v", err)
		}

		results, err := runVerifyJSON(t, VerifyOptions{})
		if err != nil {
			t.Fatalf("expected matching non-local binary to verify, got %v %+v", err, results)
		}
		if r := results[0]; r.Status != VerifyStatusVerified || r.ActualDigest != manifest.DigestBytes(content) {
			t.Errorf("unexpected result for matching non-local binary: %+v", r)
		}

		if err := os.WriteFile(outside, []byte("tampered"), 0o755); err != nil {
			t.Fatalf("write: %v", err)
		}
		results, err = runVerifyJSON(t, VerifyOptions{})
		if !errors.Is(err, ErrVerifyFailed) {
			t.Fatalf("expected ErrVerifyFailed for modified non-local binary, got %v", err)
		}
		if r := results[0]; r.Status != VerifyStatusModified || r.ActualDigest != manifest.DigestBytes([]byte("tampered")) {
			t.Errorf("unexpected result for modified non-local binary: %+v", r)
		}
	})
}

// A binary reached through a symlink that leaves binaries-path is hashed with
// manifest.DigestFile, matching pvtr run.
func TestVerify_SymlinkOutsideBinariesPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privileges on Windows")
	}
	outside := t.TempDir()
	content := []byte("plugin")
	outsideBin := filepath.Join(outside, "bin")
	if err := os.WriteFile(outsideBin, content, 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}

	cases := map[string]struct {
		noDigest   bool
		modify     bool
		unreadable bool
		wantStatus string
		wantErr    bool
		link       func(t *testing.T, binDir string)
	}{
		"binary is a symlink matching digest": {
			wantStatus: VerifyStatusVerified,
			link: func(t *testing.T, binDir string) {
				linkAt(t, outsideBin, filepath.Join(binDir, "acme/a/1.0.0/bin"))
			},
		},
		"binary is a symlink tampered": {
			modify:     true,
			wantStatus: VerifyStatusModified,
			wantErr:    true,
			link: func(t *testing.T, binDir string) {
				linkAt(t, outsideBin, filepath.Join(binDir, "acme/a/1.0.0/bin"))
			},
		},
		"binary is a symlink, no digest recorded": {
			noDigest:   true,
			wantStatus: VerifyStatusUnrecorded,
			link: func(t *testing.T, binDir string) {
				linkAt(t, outsideBin, filepath.Join(binDir, "acme/a/1.0.0/bin"))
			},
		},
		"a parent directory is a symlink matching digest": {
			wantStatus: VerifyStatusVerified,
			link: func(t *testing.T, binDir string) {
				linkAt(t, outside, filepath.Join(binDir, "acme/a/1.0.0"))
			},
		},
		"binary is an unreadable symlink": {
			unreadable: true,
			wantStatus: VerifyStatusError,
			wantErr:    true,
			link: func(t *testing.T, binDir string) {
				linkAt(t, outsideBin, filepath.Join(binDir, "acme/a/1.0.0/bin"))
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.unreadable && os.Geteuid() == 0 {
				t.Skip("chmod 000 does not block reads as root")
			}
			targetContent := content
			if tc.modify {
				targetContent = []byte("tampered")
			}
			if err := os.WriteFile(outsideBin, targetContent, 0o755); err != nil {
				t.Fatalf("write: %v", err)
			}
			if tc.unreadable {
				if err := os.Chmod(outsideBin, 0o000); err != nil {
					t.Fatalf("chmod: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(outsideBin, 0o755) })
			}
			binDir := setupVerifyDir(t, verifyPlugin{name: "acme/a", version: "1.0.0", content: content, signed: true, skipBinary: true, noDigest: tc.noDigest})
			tc.link(t, binDir)

			results, err := runVerifyJSON(t, VerifyOptions{})
			if tc.wantErr && !errors.Is(err, ErrVerifyFailed) {
				t.Fatalf("expected ErrVerifyFailed, got %v", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v %+v", err, results)
			}
			if r := results[0]; r.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q: %+v", r.Status, tc.wantStatus, r)
			}
		})
	}
}

// A symlink that stays inside binaries-path is followed, as pvtr run follows it.
func TestVerify_SymlinkInsideBinariesPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privileges on Windows")
	}
	content := []byte("plugin")
	binDir := setupVerifyDir(t, verifyPlugin{name: "acme/a", version: "1.0.0", content: content, signed: true, skipBinary: true})
	if err := os.WriteFile(filepath.Join(binDir, "real-bin"), content, 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	linkAt(t, "../../../real-bin", filepath.Join(binDir, "acme/a/1.0.0/bin"))

	results, err := runVerifyJSON(t, VerifyOptions{})
	if err != nil || results[0].Status != VerifyStatusVerified {
		t.Fatalf("expected a symlink inside binaries-path to verify, got %v %+v", err, results)
	}
}

func TestDigestInRootMatchesDigestFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bin"), []byte("some plugin bytes"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer func() { _ = root.Close() }()
	got, err := digestInRoot(root, dir, "bin")
	want, werr := manifest.DigestFile(filepath.Join(dir, "bin"))
	if err != nil || werr != nil || got != want {
		t.Errorf("digestInRoot = %q, %v; DigestFile = %q, %v", got, err, want, werr)
	}
	if _, err := digestInRoot(root, dir, "."); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("expected a directory to be refused, got %v", err)
	}
}

// linkAt creates the parent directories of link and a symlink there to target.
func linkAt(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
}

// ActualDigest is the hash verify computed, for every status where the
// binary can be read, including the ones with no digest on record.
func TestVerify_ActualDigestIsComputed(t *testing.T) {
	binDir := setupVerifyDir(t,
		verifyPlugin{name: "acme/ok", version: "1.0.0", content: []byte("ok"), signed: true},
		verifyPlugin{name: "acme/bad", version: "1.0.0", content: []byte("orig"), signed: true},
		verifyPlugin{name: "acme/old", version: "1.0.0", content: []byte("old"), signed: true, noDigest: true},
		verifyPlugin{name: "local/mine", version: "local", content: []byte("mine")},
		verifyPlugin{name: "acme/gone", version: "1.0.0", content: []byte("g"), signed: true, skipBinary: true},
	)
	if err := os.WriteFile(filepath.Join(binDir, "acme/bad/1.0.0/bin"), []byte("changed"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	want := map[string]string{
		"acme/ok@1.0.0":    manifest.DigestBytes([]byte("ok")),
		"acme/bad@1.0.0":   manifest.DigestBytes([]byte("changed")),
		"acme/old@1.0.0":   manifest.DigestBytes([]byte("old")),
		"local/mine@local": manifest.DigestBytes([]byte("mine")),
		"acme/gone@1.0.0":  "",
	}
	for _, requireSigned := range []bool{false, true} {
		viper.Set("require-signed-plugins", requireSigned)
		results, _ := runVerifyJSON(t, VerifyOptions{})
		got := verifyByKey(results)
		for key, digest := range want {
			if got[key].ActualDigest != digest {
				t.Errorf("require-signed=%v %s (%s): actualDigest = %q, want %q", requireSigned, key, got[key].Status, got[key].ActualDigest, digest)
			}
		}
		if requireSigned && got["local/mine@local"].Status != VerifyStatusRefused {
			t.Errorf("expected local/mine to be refused: %+v", got["local/mine@local"])
		}
	}
}

func TestVerify_NamedPlugins(t *testing.T) {
	setupVerifyDir(t,
		verifyPlugin{name: "acme/a", version: "1.0.0", content: []byte("a1"), signed: true},
		verifyPlugin{name: "acme/a", version: "2.0.0", content: []byte("a2"), signed: true},
		verifyPlugin{name: "acme/b", version: "1.0.0", content: []byte("b"), signed: true},
	)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"acme/a"}, "acme/a@1.0.0,acme/a@2.0.0"},
		{[]string{"acme/a@v2.0.0"}, "acme/a@2.0.0"},
		{[]string{"acme/b", " acme/b ", "acme/a@1.0.0"}, "acme/a@1.0.0,acme/b@1.0.0"},
	} {
		results, err := runVerifyJSON(t, VerifyOptions{Plugins: tc.args})
		if err != nil {
			t.Fatalf("verify %v: %v", tc.args, err)
		}
		var keys []string
		for _, r := range results {
			keys = append(keys, r.Name+"@"+r.Version)
		}
		if strings.Join(keys, ",") != tc.want {
			t.Errorf("verify %v checked %v, want %s", tc.args, keys, tc.want)
		}
	}

	for _, arg := range []string{"acme/missing", "acme/a@9.9.9"} {
		if _, err := runVerifyJSON(t, VerifyOptions{Plugins: []string{arg}}); err == nil || !strings.Contains(err.Error(), arg+" is not installed") {
			t.Errorf("verify %s: expected a not-installed error, got %v", arg, err)
		}
	}
}

// A plugin named on the command line that is not installed is a usage error
// (exit 4), the same as for outdated and update.
func TestVerify_NotInstalledIsBadUsage(t *testing.T) {
	setupVerifyDir(t,
		verifyPlugin{name: "acme/a", version: "1.0.0", binaryPath: filepath.Join("acme", "a"), content: []byte("a")},
	)

	for _, arg := range []string{"acme/missing", "acme/a@9.9.9"} {
		_, err := runVerifyJSON(t, VerifyOptions{Plugins: []string{arg}})
		if !errors.Is(err, install.ErrNotInstalled) || ExitCode(err) != BadUsage {
			t.Errorf("verify %s: got %v (exit %d), want ErrNotInstalled with BadUsage", arg, err, ExitCode(err))
		}
	}
}

func TestVerify_BareLocalNameSuggestsLocalNamespace(t *testing.T) {
	binDir := setupVerifyDir(t,
		verifyPlugin{name: "local/scan", version: "local", binaryPath: filepath.Join("local", "scan"), content: []byte("s")},
	)

	for arg, want := range map[string]string{
		"scan":       "scan is not installed in " + binDir + "; did you mean local/scan?",
		"scan@local": "scan@local is not installed in " + binDir + "; did you mean local/scan@local?",
	} {
		if _, err := runVerifyJSON(t, VerifyOptions{Plugins: []string{arg}}); err == nil || err.Error() != want {
			t.Errorf("verify %s: expected %q, got %v", arg, want, err)
		}
	}
}

func TestVerify_NothingInstalled(t *testing.T) {
	binDir := setupVerifyDir(t)

	out, err := runVerifyText(t, VerifyOptions{})
	if err != nil || !strings.Contains(out, "No plugins are installed in "+binDir) {
		t.Errorf("unexpected result: %v\n%s", err, out)
	}
	results, err := runVerifyJSON(t, VerifyOptions{})
	if err != nil || results == nil || len(results) != 0 {
		t.Errorf("expected an empty JSON array, got %v, %v", results, err)
	}
}

func TestVerify_MalformedManifest(t *testing.T) {
	binDir := setupVerifyDir(t)
	if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte("not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := runVerifyJSON(t, VerifyOptions{}); err == nil || !strings.Contains(err.Error(), "loading plugin manifest") {
		t.Errorf("expected a manifest error, got %v", err)
	}
}

// TestVerify_AgreesWithRun checks verify and the pre-exec check pvtr run
// applies reach the same verdict on the same entries.
func TestVerify_AgreesWithRun(t *testing.T) {
	binDir := setupVerifyDir(t,
		verifyPlugin{name: "acme/ok", version: "1.0.0", content: []byte("ok"), signed: true},
		verifyPlugin{name: "acme/bad", version: "1.0.0", content: []byte("orig"), signed: true},
	)
	if err := os.WriteFile(filepath.Join(binDir, "acme/bad/1.0.0/bin"), []byte("changed"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	results, _ := runVerifyJSON(t, VerifyOptions{})
	for _, r := range results {
		entry := m.FindVersion(r.Name, r.Version)
		runErr := verifyInstalledBinary(entry, r.BinaryPath, false)
		if (runErr != nil) != r.Failed() {
			t.Errorf("%s@%s: verify says failed=%v, run check says %v", r.Name, r.Version, r.Failed(), runErr)
		}
	}
}

// TestVerify_AgreesWithRunUnderRequireSigned covers the policy side of the
// shared check too: unsigned and unrecorded entries are refused by both, and
// verify reports run's reason without the ErrPluginVerification prefix.
func TestVerify_AgreesWithRunUnderRequireSigned(t *testing.T) {
	binDir := setupVerifyDir(t,
		verifyPlugin{name: "acme/ok", version: "1.0.0", content: []byte("ok"), signed: true},
		verifyPlugin{name: "acme/bad", version: "1.0.0", content: []byte("orig"), signed: true},
		verifyPlugin{name: "acme/gone", version: "1.0.0", content: []byte("g"), signed: true, skipBinary: true},
		verifyPlugin{name: "acme/old", version: "1.0.0", content: []byte("o"), signed: true, noDigest: true},
		verifyPlugin{name: "local/mine", version: "local", content: []byte("l")},
	)
	if err := os.WriteFile(filepath.Join(binDir, "acme/bad/1.0.0/bin"), []byte("changed"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	viper.Set("require-signed-plugins", true)
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	results, _ := runVerifyJSON(t, VerifyOptions{})
	if len(results) != 5 {
		t.Fatalf("expected 5 results, got %+v", results)
	}
	for _, r := range results {
		entry := m.FindVersion(r.Name, r.Version)
		runErr := verifyInstalledBinary(entry, r.BinaryPath, true)
		if (runErr != nil) != r.Failed() {
			t.Errorf("%s@%s: verify says failed=%v, run check says %v", r.Name, r.Version, r.Failed(), runErr)
		}
		if runErr != nil && r.Status != VerifyStatusModified && !strings.HasSuffix(runErr.Error(), r.Message) {
			t.Errorf("%s@%s: verify message %q is not run's reason %q", r.Name, r.Version, r.Message, runErr)
		}
	}
	want := map[string]string{
		"acme/ok@1.0.0": VerifyStatusVerified, "acme/bad@1.0.0": VerifyStatusModified,
		"acme/gone@1.0.0": VerifyStatusMissing, "acme/old@1.0.0": VerifyStatusRefused,
		"local/mine@local": VerifyStatusRefused,
	}
	for key, status := range want {
		if got := verifyByKey(results)[key].Status; got != status {
			t.Errorf("%s: status %q, want %q", key, got, status)
		}
	}
}

// The typed errors keep the text pvtr run has always printed, and wrap
// ErrPluginVerification exactly where they did before.
func TestBinaryCheckError_TextUnchanged(t *testing.T) {
	entry := &manifest.Plugin{Name: "acme/scanner", Version: "1.0.0", Coordinate: "acme/scanner"}
	hint := "reinstall it with `pvtr install acme/scanner@1.0.0`"

	err := checkSignedPolicy(&manifest.Plugin{Name: "local/mine", Version: "local"}, true)
	if want := "plugin failed verification: local/mine@local is not signed (installed from a local binary or without verification) and require-signed-plugins is enabled"; err == nil || err.Error() != want || !errors.Is(err, ErrPluginVerification) {
		t.Errorf("unsigned: got %v", err)
	}

	signedNoDigest := *entry
	signedNoDigest.IndexDigest, signedNoDigest.SignerIdentity = "sha256:i", "keyless:x"
	err = checkSignedPolicy(&signedNoDigest, true)
	if want := "plugin failed verification: acme/scanner@1.0.0 has no recorded binary digest (installed by an older pvtr); " + hint + " to run with require-signed-plugins enabled"; err == nil || err.Error() != want {
		t.Errorf("no digest: got %v", err)
	}

	recorded := *entry
	recorded.BinaryDigest = manifest.DigestBytes([]byte("x"))
	missing := filepath.Join(t.TempDir(), "bin")
	err = verifyBinaryDigest(&recorded, missing)
	if want := "acme/scanner@1.0.0 binary is missing at " + missing + "; " + hint; err == nil || err.Error() != want || errors.Is(err, ErrPluginVerification) {
		t.Errorf("missing: got %v (a missing binary must not read as a refusal)", err)
	}

	err = checkBinaryDigest(&recorded, "p", func(string) (string, error) { return "", errors.New("permission denied") })
	if want := "plugin failed verification: hashing acme/scanner@1.0.0 binary: permission denied"; err == nil || err.Error() != want || !errors.Is(err, ErrPluginVerification) {
		t.Errorf("unreadable: got %v", err)
	}
}

// Versions are ordered as semver, so 1.9.0 is listed before 1.10.0, and a
// requested version matches with or without a leading "v".
func TestVerify_SemverOrderAndVersionMatch(t *testing.T) {
	setupVerifyDir(t,
		verifyPlugin{name: "acme/scanner", version: "1.10.0", content: []byte("a")},
		verifyPlugin{name: "acme/scanner", version: "1.9.0", content: []byte("b")},
		verifyPlugin{name: "acme/scanner", version: "1.2.0", content: []byte("c")},
	)

	results, err := runVerifyJSON(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("VerifyInstalledPlugins: %v", err)
	}
	var got []string
	for _, r := range results {
		got = append(got, r.Version)
	}
	if want := []string{"1.2.0", "1.9.0", "1.10.0"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("versions listed as %v, want %v", got, want)
	}

	results, err = runVerifyJSON(t, VerifyOptions{Plugins: []string{"acme/scanner@v1.9.0"}})
	if err != nil || len(results) != 1 || results[0].Version != "1.9.0" {
		t.Errorf("expected acme/scanner@v1.9.0 to match 1.9.0, got %+v, %v", results, err)
	}
}

// verify reports a modified binary from the same check pvtr run makes, and
// that check's error reads as it did before it carried the digests.
func TestVerifyBinaryDigest_MismatchCarriesDigests(t *testing.T) {
	binDir := setupVerifyDir(t, verifyPlugin{name: "acme/scanner", version: "1.0.0", content: []byte("original"), signed: true})
	path := filepath.Join(binDir, "acme/scanner", "1.0.0", "bin")
	if err := os.WriteFile(path, []byte("changed"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	entry := &manifest.Plugin{Name: "acme/scanner", Version: "1.0.0", Coordinate: "acme/scanner", BinaryDigest: manifest.DigestBytes([]byte("original"))}

	err := verifyBinaryDigest(entry, path)
	var mismatch *digestMismatchError
	if !errors.As(err, &mismatch) || !errors.Is(err, ErrPluginVerification) {
		t.Fatalf("expected a digest mismatch wrapping ErrPluginVerification, got %v", err)
	}
	if want := manifest.DigestBytes([]byte("changed")); mismatch.got != want {
		t.Errorf("got digest %s, want %s", mismatch.got, want)
	}
	want := "plugin failed verification: acme/scanner@1.0.0 binary at " + path +
		" does not match the digest recorded at install (got " + mismatch.got + ", want " + entry.BinaryDigest +
		"); it may have been tampered with. Refusing to run: " + reinstallHint(entry) + " (autoinstall will not replace an installed plugin)"
	if err.Error() != want {
		t.Errorf("message changed:\n got %s\nwant %s", err, want)
	}
}

type failingVerifyWriter struct {
	err error
}

func (w failingVerifyWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestVerifyInstalledPlugins_WriteErrorsReturnInternalError(t *testing.T) {
	writeErr := errors.New("broken pipe")
	for _, tc := range []struct {
		name     string
		plugins  []verifyPlugin
		jsonMode bool
	}{
		{"empty store table", nil, false},
		{"verified plugin table", []verifyPlugin{{name: "acme/scanner", version: "1.0.0", content: []byte("ok"), signed: true}}, false},
		{"verified plugin json", []verifyPlugin{{name: "acme/scanner", version: "1.0.0", content: []byte("ok"), signed: true}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupVerifyDir(t, tc.plugins...)
			err := VerifyInstalledPlugins(failingVerifyWriter{err: writeErr}, VerifyOptions{JSON: tc.jsonMode})
			if !errors.Is(err, writeErr) {
				t.Fatalf("error = %v, want %v", err, writeErr)
			}
			if ExitCode(err) != InternalError {
				t.Errorf("exit = %d, want %d (InternalError)", ExitCode(err), InternalError)
			}
		})
	}
}
