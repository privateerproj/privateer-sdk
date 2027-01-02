package plugintest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/pluginkit/plugintest"
)

// fakeT records what plugintest reports, so a test can check failures that
// would otherwise fail the test itself.
type fakeT struct {
	testing.TB
	dir      string
	errors   []string
	fatal    string
	cleanups []func()
}

func (f *fakeT) Helper()                {}
func (f *fakeT) Logf(string, ...any)    {}
func (f *fakeT) TempDir() string        { return f.dir }
func (f *fakeT) Cleanup(cleanup func()) { f.cleanups = append(f.cleanups, cleanup) }
func (f *fakeT) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}
func (f *fakeT) Fatalf(format string, args ...any) {
	f.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// record runs fn with a fakeT in its own goroutine, so Fatalf can stop it,
// then runs the cleanups fn registered, as the testing package would.
func record(t *testing.T, fn func(tb testing.TB)) *fakeT {
	t.Helper()
	f := &fakeT{TB: t, dir: t.TempDir()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(f)
	}()
	<-done
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
	return f
}

func (f *fakeT) wantClean(t *testing.T) {
	t.Helper()
	if f.fatal != "" || len(f.errors) > 0 {
		t.Fatalf("unexpected failure: fatal=%q errors=%q", f.fatal, f.errors)
	}
}

func (f *fakeT) wantFatal(t *testing.T, contains string) {
	t.Helper()
	if !strings.Contains(f.fatal, contains) {
		t.Fatalf("fatal = %q, want it to contain %q", f.fatal, contains)
	}
}

func (f *fakeT) wantError(t *testing.T, contains string) {
	t.Helper()
	for _, e := range f.errors {
		if strings.Contains(e, contains) {
			return
		}
	}
	t.Fatalf("errors = %q, want one containing %q", f.errors, contains)
}

var goodBuckets = []Bucket{{Name: "logs", KeyID: "key-1", RecoverDays: 30, Owner: "ops"}}

func TestRunSuite_Results(t *testing.T) {
	tests := []struct {
		name    string
		payload Payload
		want    map[string]gemara.Result
		overall gemara.Result
	}{
		{
			name:    "every step passes",
			payload: Payload{TrustedKeys: []string{"key-1"}, Buckets: goodBuckets},
			want: map[string]gemara.Result{
				"EXAMPLE.Storage.C01.TR01": gemara.Passed,
				"EXAMPLE.Storage.C01.TR02": gemara.Passed,
				"EXAMPLE.Storage.C02.TR01": gemara.Passed,
				"EXAMPLE.Storage.C02.TR02": gemara.Passed,
			},
			overall: gemara.Passed,
		},
		{
			name:    "an untrusted key fails one requirement",
			payload: Payload{TrustedKeys: []string{"key-2"}, Buckets: goodBuckets},
			want: map[string]gemara.Result{
				"EXAMPLE.Storage.C01.TR01": gemara.Failed,
				"EXAMPLE.Storage.C01.TR02": gemara.Passed,
			},
			overall: gemara.Failed,
		},
		{
			name:    "a bucket with no owner needs review",
			payload: Payload{TrustedKeys: []string{"key-1"}, Buckets: []Bucket{{Name: "tmp", KeyID: "key-1", RecoverDays: 7}}},
			want: map[string]gemara.Result{
				"EXAMPLE.Storage.C02.TR01": gemara.Passed,
				"EXAMPLE.Storage.C02.TR02": gemara.NeedsReview,
			},
			overall: gemara.NeedsReview,
		},
		{
			name:    "an empty payload is unknown",
			payload: Payload{},
			want: map[string]gemara.Result{
				"EXAMPLE.Storage.C01.TR01": gemara.Unknown,
				"EXAMPLE.Storage.C02.TR02": gemara.Passed,
			},
			overall: gemara.Unknown,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := plugintest.RunSuite(t, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, tt.payload, plugintest.Options{})
			for id, want := range tt.want {
				r.Expect(t, id, want, "")
			}
			if got := r.Result(); got != tt.overall {
				t.Errorf("Result() = %v, want %v", got, tt.overall)
			}
		})
	}
}

func TestRunSuite_Applicability(t *testing.T) {
	payload := Payload{TrustedKeys: []string{"key-1"}, Buckets: goodBuckets}

	t.Run("empty runs every requirement", func(t *testing.T) {
		r := plugintest.RunSuite(t, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, payload, plugintest.Options{})
		r.Expect(t, "EXAMPLE.Storage.C01.TR01", gemara.Passed, "")
		r.Expect(t, "EXAMPLE.Storage.C02.TR02", gemara.Passed, "")
	})

	t.Run("a narrower value skips requirements that do not apply", func(t *testing.T) {
		r := plugintest.RunSuite(t, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, payload,
			plugintest.Options{Applicability: []string{"tlp-green"}})
		r.Expect(t, "EXAMPLE.Storage.C01.TR01", gemara.NotApplicable, "tlp-green")
		r.Expect(t, "EXAMPLE.Storage.C01.TR02", gemara.Passed, "")
		r.Expect(t, "EXAMPLE.Storage.C02.TR02", gemara.Passed, "")
	})
}

func TestRunSuite_StepIDTypo(t *testing.T) {
	steps := map[string][]TypedStep{
		"EXAMPLE.Storage.C1.TR01":  {BucketsUseTrustedKeys},
		"EXAMPLE.Storage.C01.TR02": {BucketsAreEncrypted},
		"EXAMPLE.Storage.C02.TR01": {BucketsAreRecoverable},
		"EXAMPLE.Storage.C02.TR02": {BucketOwnersAreKnown},
	}
	f := record(t, func(tb testing.TB) {
		plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", steps, Payload{Buckets: goodBuckets}, plugintest.Options{})
	})
	if f.fatal != "" {
		t.Fatalf("unexpected fatal: %q", f.fatal)
	}
	if len(f.errors) != 1 {
		t.Fatalf("errors = %q, want exactly one", f.errors)
	}
	f.wantError(t, `steps has "EXAMPLE.Storage.C1.TR01"`)
}

func TestRunSuite_Fails(t *testing.T) {
	noApplicability := fstest.MapFS{"catalogs/c.yaml": {Data: []byte(`metadata:
  id: EMPTY
controls:
  - id: EMPTY.C01
    assessment-requirements:
      - id: EMPTY.C01.TR01
        text: A requirement with no applicability.
`)}}
	notYAML := fstest.MapFS{"catalogs/c.yaml": {Data: []byte("controls: [")}}

	tests := []struct {
		name     string
		catalogs plugintest.Catalogs
		id       string
		opts     plugintest.Options
		want     string
	}{
		{"nil file system", plugintest.Catalogs{Dir: "catalogs"}, "EXAMPLE.Storage", plugintest.Options{}, "Catalogs.FS is nil"},
		{"nil file system with applicability set", plugintest.Catalogs{Dir: "catalogs"}, "EXAMPLE.Storage", plugintest.Options{Applicability: []string{"tlp-green"}}, "Catalogs.FS is nil"},
		{"missing directory", plugintest.Catalogs{FS: os.DirFS("testdata"), Dir: "nope"}, "EXAMPLE.Storage", plugintest.Options{}, `reading catalogs in "nope"`},
		{"unparsable catalog", plugintest.Catalogs{FS: notYAML, Dir: "catalogs"}, "EXAMPLE.Storage", plugintest.Options{}, "parsing catalog"},
		{"unparsable catalog with applicability set", plugintest.Catalogs{FS: notYAML, Dir: "catalogs"}, "EXAMPLE.Storage", plugintest.Options{Applicability: []string{"tlp-green"}}, `reading catalogs in "catalogs"`},
		{"no applicability values", plugintest.Catalogs{FS: noApplicability, Dir: "catalogs"}, "EMPTY", plugintest.Options{}, "set Options.Applicability"},
		{"unknown catalog id", catalogs, "EXAMPLE.Compute", plugintest.Options{}, `adding catalog "EXAMPLE.Compute"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := record(t, func(tb testing.TB) {
				plugintest.RunSuite(tb, tt.catalogs, tt.id, Suite_EXAMPLE_Storage, Payload{}, tt.opts)
			})
			f.wantFatal(t, tt.want)
		})
	}

	t.Run("no steps", func(t *testing.T) {
		f := record(t, func(tb testing.TB) {
			plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", map[string][]TypedStep{}, Payload{}, plugintest.Options{})
		})
		f.wantFatal(t, "no requirement in it has a step")
	})
}

// RunSuite reads Catalogs.Dir the way the SDK loader does, so a Dir built
// with filepath.Join, data\catalogs on Windows, works for both or neither.
func TestRunSuite_DirLikeTheLoader(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "catalogs", "storage.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"data/catalogs/storage.yaml": {Data: data}}
	for _, dir := range []string{"data/catalogs", filepath.Join("data", "catalogs"), `data\catalogs`} {
		t.Run(dir, func(t *testing.T) {
			loaderErr := (&pluginkit.EvaluationOrchestrator{}).AddReferenceCatalogs(dir, files)
			// No Applicability, so RunSuite reads Dir itself for the values.
			f := record(t, func(tb testing.TB) {
				plugintest.RunSuite(tb, plugintest.Catalogs{FS: files, Dir: dir}, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, Payload{}, plugintest.Options{})
			})
			if (loaderErr == nil) != (f.fatal == "") {
				t.Errorf("the loader says %v, RunSuite says %q", loaderErr, f.fatal)
			}
		})
	}
}

func TestRunSuite_ResetsConfigAndWritesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	f := record(t, func(tb testing.TB) {
		r := plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage,
			Payload{TrustedKeys: []string{"key-1"}, Buckets: goodBuckets}, plugintest.Options{})
		if !viper.IsSet("policy.catalogs") {
			tb.Errorf("policy.catalogs is not set during the run")
		}
		r.Expect(tb, "EXAMPLE.Storage.C01.TR01", gemara.Passed, "")
	})
	f.wantClean(t)

	if viper.IsSet("policy.catalogs") || viper.IsSet("service") {
		t.Error("viper still has the run's settings after the test ended")
	}
	for _, dir := range []string{home, f.dir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("%s has %d entries after the run, want none", dir, len(entries))
		}
	}
}

func TestResults_Requirement(t *testing.T) {
	f := record(t, func(tb testing.TB) {
		r := plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, Payload{Buckets: goodBuckets}, plugintest.Options{})
		if got := r.Requirement(tb, "EXAMPLE.Storage.C02.TR01"); got.Requirement.EntryId != "EXAMPLE.Storage.C02.TR01" {
			tb.Errorf("Requirement returned %q", got.Requirement.EntryId)
		}
		r.Requirement(tb, "EXAMPLE.Storage.C09.TR01")
		tb.Errorf("Requirement did not stop the test")
	})
	if len(f.errors) != 0 {
		t.Fatalf("errors = %q, want none", f.errors)
	}
	f.wantFatal(t, `requirement "EXAMPLE.Storage.C09.TR01" is not in the results`)
	f.wantFatal(t, "EXAMPLE.Storage.C01.TR01")
}

func TestResults_Expect(t *testing.T) {
	payload := Payload{TrustedKeys: []string{"key-1"}, Buckets: goodBuckets}
	tests := []struct {
		name    string
		want    gemara.Result
		message string
		errors  []string
	}{
		{"result and message match", gemara.Passed, "trusted key", nil},
		{"empty message matches any", gemara.Passed, "", nil},
		{"wrong result", gemara.Failed, "", []string{"result Passed, want Failed"}},
		{"wrong message", gemara.Passed, "untrusted", []string{`does not contain "untrusted"`}},
		{"both wrong", gemara.NeedsReview, "untrusted", []string{"want Needs Review", `does not contain "untrusted"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := record(t, func(tb testing.TB) {
				r := plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, payload, plugintest.Options{})
				r.Expect(tb, "EXAMPLE.Storage.C01.TR01", tt.want, tt.message)
			})
			if f.fatal != "" || len(f.errors) != len(tt.errors) {
				t.Fatalf("fatal=%q errors=%q, want %d errors", f.fatal, f.errors, len(tt.errors))
			}
			for _, want := range tt.errors {
				f.wantError(t, want)
			}
		})
	}
}

func TestResults_Golden(t *testing.T) {
	golden := filepath.Join(t.TempDir(), "testdata", "storage.golden")
	good := Payload{TrustedKeys: []string{"key-1"}, Buckets: goodBuckets}
	bad := Payload{TrustedKeys: []string{"key-1"}, Buckets: []Bucket{{Name: "logs", KeyID: "key-1", RecoverDays: 1, Owner: "ops"}}}
	golden1 := func(p Payload) *fakeT {
		return record(t, func(tb testing.TB) {
			r := plugintest.RunSuite(tb, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, p, plugintest.Options{})
			r.Golden(tb, golden)
		})
	}

	t.Run("a missing file says how to create it", func(t *testing.T) {
		golden1(good).wantFatal(t, plugintest.UpdateEnv+"=1")
	})

	t.Run("update writes the file", func(t *testing.T) {
		t.Setenv(plugintest.UpdateEnv, "1")
		golden1(good).wantClean(t)
		data, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		want := "EXAMPLE.Storage.C01.TR01\tPassed\tevery bucket uses a trusted key\n" +
			"EXAMPLE.Storage.C01.TR02\tPassed\tevery bucket is encrypted\n" +
			"EXAMPLE.Storage.C02.TR01\tPassed\tevery bucket is recoverable for 7 days or more\n" +
			"EXAMPLE.Storage.C02.TR02\tPassed\tevery bucket has an owner\n"
		if string(data) != want {
			t.Errorf("golden file:\n%s\nwant:\n%s", data, want)
		}
	})

	t.Run("the same results match", func(t *testing.T) {
		golden1(good).wantClean(t)
	})

	t.Run("changed results show the lines that differ", func(t *testing.T) {
		f := golden1(bad)
		f.wantError(t, "- EXAMPLE.Storage.C02.TR01\tPassed\tevery bucket is recoverable for 7 days or more")
		f.wantError(t, "+ EXAMPLE.Storage.C02.TR01\tFailed\tbucket logs is recoverable for 1 days")
		if strings.Contains(f.errors[0], "C01.TR01") {
			t.Errorf("diff lists an unchanged line:\n%s", f.errors[0])
		}
	})
}

func TestConfig(t *testing.T) {
	f := record(t, func(tb testing.TB) {
		c := plugintest.Config(tb, map[string]any{"bucket-prefix": "prod-", "regions": []string{"eu-west-1"}})
		if got := c.GetString("bucket-prefix"); got != "prod-" {
			tb.Errorf(`GetString("bucket-prefix") = %q, want "prod-"`, got)
		}
		if got := c.GetStringSlice("regions"); len(got) != 1 || got[0] != "eu-west-1" {
			tb.Errorf(`GetStringSlice("regions") = %q, want [eu-west-1]`, got)
		}
		if c.Write {
			tb.Errorf("Config has Write set; a test must not write results")
		}
	})
	f.wantClean(t)
	if viper.IsSet("vars") {
		t.Error("viper still has the vars after the test ended")
	}
}
