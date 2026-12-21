package harness

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"
)

var coordinateCases = []struct {
	arg   string
	valid bool
	want  string // part of the error for an invalid arg
}{
	{"acme/scanner", true, ""},
	{"acme/scanner@1.2.0", true, ""},
	{"acme/scanner@v1.2.0", true, ""},
	{" acme/scanner ", true, ""},
	{"acme.io/scanner_v2-beta", true, ""},
	{"", false, "must not be empty"},
	{"scanner", false, "is not a grc.store coordinate"},
	{"local/foo", false, `namespace "local" is reserved`},
	{"LOCAL/foo", false, `namespace "LOCAL" is reserved`},
	{"Catalogs/foo", false, `namespace "Catalogs" is reserved`},
	{"-acme/foo", false, "invalid namespace"},
	{"/foo", false, "invalid namespace"},
	{"acme/", false, "invalid plugin id"},
	{"acme/foo/bar", false, "invalid plugin id"},
	{"acme/foo;rm", false, "invalid plugin id"},
}

func TestValidateCoordinate(t *testing.T) {
	for _, c := range coordinateCases {
		err := ValidateCoordinate(c.arg)
		switch {
		case c.valid && err != nil:
			t.Errorf("ValidateCoordinate(%q) = %v, want nil", c.arg, err)
		case !c.valid && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("ValidateCoordinate(%q) = %v, want an error containing %q", c.arg, err, c.want)
		}
	}
}

// ValidateCoordinate agrees with what `pvtr install` does: an argument it
// rejects is refused without contacting the hub, and one it accepts goes on
// to a hub lookup. A local hub counts the requests.
func TestValidateCoordinate_AgreesWithInstall(t *testing.T) {
	var requests atomic.Int64
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(hub.Close)

	for _, c := range coordinateCases {
		if strings.TrimSpace(c.arg) == "" {
			continue // the install command needs an argument
		}
		t.Run(c.arg, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set("hub-url", hub.URL)
			viper.Set("binaries-path", t.TempDir())

			cmd := GetInstallCmd(func() Writer { return tabwriter.NewWriter(&bytes.Buffer{}, 0, 0, 1, ' ', 0) })
			cmd.SetArgs([]string{c.arg})
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			before := requests.Load()
			if err := cmd.ExecuteContext(context.Background()); err == nil {
				t.Fatal("expected the install to fail against the test hub")
			}
			reachedHub := requests.Load() > before

			if accepted := ValidateCoordinate(c.arg) == nil; accepted != reachedHub {
				t.Errorf("ValidateCoordinate accepts %q = %v, but install reached the hub = %v", c.arg, accepted, reachedHub)
			}
		})
	}
}
