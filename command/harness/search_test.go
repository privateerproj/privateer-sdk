package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// searchBufWriter is a minimal Writer capturing output and recording Flush.
type searchBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *searchBufWriter) Flush() error {
	b.flushed = true
	return nil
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
	if strings.Contains(GetSearchCmd(func() Writer { return nil }).Long, "pvtr info") {
		t.Error("the help points at pvtr info, which lands separately (#426)")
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
