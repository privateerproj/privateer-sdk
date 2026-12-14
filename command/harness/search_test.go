package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// searchBufWriter is a minimal Writer capturing output and recording Flush.
type searchBufWriter struct {
	bytes.Buffer
	flushed  bool
	flushErr error
	writeErr error
}

func (b *searchBufWriter) Write(p []byte) (int, error) {
	if b.writeErr != nil {
		return 0, b.writeErr
	}
	return b.Buffer.Write(p)
}

func (b *searchBufWriter) Flush() error {
	b.flushed = true
	return b.flushErr
}

func TestSearchCmd_FlushError(t *testing.T) {
	searchFixture(t)
	want := errors.New("output unavailable")
	w := &searchBufWriter{flushErr: want}
	cmd := GetSearchCmd(func() Writer { return w })
	cmd.SetArgs([]string{"--json"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); !errors.Is(err, want) || ExitCode(err) != InternalError {
		t.Fatalf("Execute() error = %v (exit %d), want flush error with InternalError", err, ExitCode(err))
	}
}

func TestSearchCmd_WriteErrorStillFlushes(t *testing.T) {
	searchFixture(t)
	writeErr := errors.New("write failed")
	flushErr := errors.New("flush failed")
	for _, args := range [][]string{{"github"}, {"github", "--json"}} {
		w := &searchBufWriter{writeErr: writeErr, flushErr: flushErr}
		cmd := GetSearchCmd(func() Writer { return w })
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		err := cmd.Execute()
		if !w.flushed {
			t.Errorf("args %v: writer was not flushed", args)
		}
		if !errors.Is(err, writeErr) || errors.Is(err, flushErr) || ExitCode(err) != InternalError {
			t.Errorf("args %v: error = %v, want original write error", args, err)
		}
	}
}

func TestSearchCmd_SearchErrorStillFlushes(t *testing.T) {
	searchFixture(t)
	manifestPath := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
	if err := os.WriteFile(manifestPath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	flushErr := errors.New("flush failed")
	w := &searchBufWriter{flushErr: flushErr}
	cmd := GetSearchCmd(func() Writer { return w })
	cmd.SetArgs([]string{"--json"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	if !w.flushed {
		t.Error("writer was not flushed after search failure")
	}
	if err == nil || !strings.Contains(err.Error(), "loading plugin manifest") || errors.Is(err, flushErr) || ExitCode(err) != InternalError {
		t.Errorf("error = %v, want manifest error rather than flush error", err)
	}
}

func TestSearchCmd_ExitCodes(t *testing.T) {
	writeErr := errors.New("write failed")
	flushErr := errors.New("flush failed")
	for _, tc := range []struct {
		name       string
		args       []string
		setup      func(*testing.T, *searchBufWriter)
		wantCode   int
		wantText   string
		wantOutput string
		wantCause  error
	}{
		{name: "text success", args: []string{"github"}, wantOutput: "openssf/github-repo\t0.33.2\tyes\t-\n"},
		{name: "JSON success", args: []string{"github", "--signed", "--json"}, wantOutput: "\"coordinate\": \"openssf/github-repo\""},
		{name: "text no matches", args: []string{"missing"}, wantOutput: "No plugins matching \"missing\""},
		{name: "JSON no matches", args: []string{"missing", "--json"}, wantOutput: "[]\n"},
		{name: "hub failure", wantCode: InternalError, wantText: "listing plugins on grc.store", setup: func(t *testing.T, _ *searchBufWriter) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)
			viper.Set("hub-url", srv.URL)
		}},
		{name: "manifest failure", wantCode: InternalError, wantText: "loading plugin manifest", setup: func(t *testing.T, _ *searchBufWriter) {
			path := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
			if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "text write failure", args: []string{"github"}, wantCode: InternalError, wantText: "writing search results: write failed", wantCause: writeErr, setup: func(_ *testing.T, w *searchBufWriter) { w.writeErr = writeErr }},
		{name: "JSON write failure", args: []string{"github", "--json"}, wantCode: InternalError, wantText: "writing JSON: write failed", wantCause: writeErr, setup: func(_ *testing.T, w *searchBufWriter) { w.writeErr = writeErr }},
		{name: "flush failure", args: []string{"github"}, wantCode: InternalError, wantText: "flush failed", wantCause: flushErr, wantOutput: "openssf/github-repo\t0.33.2\tyes\t-\n", setup: func(_ *testing.T, w *searchBufWriter) { w.flushErr = flushErr }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searchFixture(t)
			w := &searchBufWriter{}
			if tc.setup != nil {
				tc.setup(t, w)
			}
			cmd := GetSearchCmd(func() Writer { return w })
			cmd.SetArgs(tc.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			err := cmd.Execute()
			if got := ExitCode(err); got != tc.wantCode {
				t.Errorf("exit code = %d, want %d (error: %v)", got, tc.wantCode, err)
			}
			if tc.wantCode == 0 && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if tc.wantText != "" && (err == nil || !strings.Contains(err.Error(), tc.wantText)) {
				t.Errorf("error = %v, want text %q", err, tc.wantText)
			}
			if tc.wantCause != nil && !errors.Is(err, tc.wantCause) {
				t.Errorf("error = %v, want errors.Is with %v", err, tc.wantCause)
			}
			if tc.wantCode == InternalError {
				var coded *ExitCodeError
				if !errors.As(err, &coded) || coded.Code != InternalError {
					t.Errorf("error = %v, want errors.As to *ExitCodeError with InternalError", err)
				}
			}
			if !w.flushed {
				t.Error("writer was not flushed")
			}
			if tc.wantOutput != "" && !strings.Contains(w.String(), tc.wantOutput) {
				t.Errorf("output = %q, want %q", w.String(), tc.wantOutput)
			}
		})
	}
}

func TestSearchCmd_InvalidFlag(t *testing.T) {
	searchFixture(t)
	w := &searchBufWriter{}
	cmd := GetSearchCmd(func() Writer { return w })
	cmd.SetArgs([]string{"--nope"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	if err == nil || ExitCode(err) != BadUsage || !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("error = %v (exit %d), want invalid flag with BadUsage", err, ExitCode(err))
	}
	if w.flushed {
		t.Error("writer flushed although RunE was not called")
	}
}

// searchFixture serves a hub listing two plugins, one signed, and an empty
// binaries-path.
func searchFixture(t *testing.T) {
	t.Helper()
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"items":[{"namespace":"openssf","plugin_id":"github-repo","latest_version":"0.33.2","signed":true},
			{"namespace":"acme","plugin_id":"github-lint","latest_version":"1.0.0","signed":false}]}`)
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
}

func runSearchCmd(t *testing.T, args ...string) (*searchBufWriter, error) {
	t.Helper()
	w := &searchBufWriter{}
	cmd := GetSearchCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetSearchCmd_Shape(t *testing.T) {
	if !strings.Contains(GetSearchCmd(func() Writer { return nil }).Long, "pvtr info <plugin>") {
		t.Error("expected the help to point at pvtr info")
	}
	cmd := GetSearchCmd(func() Writer { return &searchBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "search") || !cmd.SilenceUsage {
		t.Errorf("unexpected command: use=%q", cmd.Use)
	}
	for _, flag := range []string{"json", "signed"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected --%s", flag)
		}
	}
}

func TestSearchCmd(t *testing.T) {
	searchFixture(t)

	w, err := runSearchCmd(t, "github")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(w.String(), "openssf/github-repo") || !strings.Contains(w.String(), "acme/github-lint") || !w.flushed {
		t.Errorf("unexpected output (flushed=%v):\n%s", w.flushed, w.String())
	}

	w, err = runSearchCmd(t, "github", "--signed", "--json")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	var results []install.SearchResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].Coordinate != "openssf/github-repo" {
		t.Errorf("unexpected results: %+v", results)
	}
}
