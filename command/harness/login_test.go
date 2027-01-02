package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

const (
	logoutHubIssuer   = "https://auth.example.test/realms/hub"
	logoutOtherIssuer = "https://auth.example.test/realms/other"
)

// seedCredentials writes a pvtr credential store under a temp XDG_DATA_HOME
// holding a token for each issuer, and returns its path.
func seedCredentials(t *testing.T, issuers ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "xdg")
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(dir, "pvtr", "credentials.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	entries := make([]string, 0, len(issuers))
	for _, iss := range issuers {
		entries = append(entries, fmt.Sprintf(`%q:{"issuer":%q,"access_token":"a","refresh_token":"r","expires_at":"2099-01-01T00:00:00Z"}`, iss, iss))
	}
	data := `{"version":1,"credentials":{` + strings.Join(entries, ",") + `}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// logoutHub serves a discovery document with the given oidc_issuer (none when
// empty) and points hub-url at it.
func logoutHub(t *testing.T, issuer string) {
	t.Helper()
	t.Cleanup(viper.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/grc-store-configuration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"registry_url":"http://%s","oidc_issuer":%q}`, r.Host, issuer)
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
}

func runLogoutCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	w := &infoBufWriter{}
	cmd := GetLogoutCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	if !w.flushed {
		t.Error("logout did not flush its writer")
	}
	return w.String(), err
}

// A config that failed to load would fall back to the public hub, so login
// refuses it instead of starting a device grant against the wrong hub.
func TestLogin_RefusesAConfigThatDidNotLoad(t *testing.T) {
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("hub must not be contacted for an unreadable config")
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	err := runLogin(context.Background(), &infoBufWriter{})
	if !errors.Is(err, loadErr) {
		t.Fatalf("expected the config load error, got: %v", err)
	}
}

// A config that failed to load would fall back to the public hub, so logout
// must not remove the public issuer's credentials when the real hub is unknown.
func TestLogout_RefusesAConfigThatDidNotLoad(t *testing.T) {
	path := seedCredentials(t, logoutHubIssuer)
	logoutHub(t, logoutHubIssuer)
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runLogoutCmd(t); !errors.Is(err, loadErr) {
		t.Fatalf("expected the config load error, got: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("logout changed the credential store despite the unreadable config")
	}
}

func TestLogout_ForgetsOnlyTheHubIssuer(t *testing.T) {
	path := seedCredentials(t, logoutHubIssuer, logoutOtherIssuer)
	logoutHub(t, logoutHubIssuer)

	out, err := runLogoutCmd(t)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	if out != "Logged out.\n" {
		t.Errorf("output = %q", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the other issuer's credentials should remain: %v", err)
	}
	if strings.Contains(string(data), logoutHubIssuer) || !strings.Contains(string(data), logoutOtherIssuer) {
		t.Errorf("expected only %s to be removed, store is now:\n%s", logoutHubIssuer, data)
	}
}

// Without --all, a hub that is unreachable or advertises no issuer must not
// cost the user their other issuers' credentials: logout fails, removes
// nothing, and points at --all.
func TestLogout_KeepsCredentialsWhenTheIssuerIsUnknown(t *testing.T) {
	unreachable := httptest.NewServer(http.NotFoundHandler())
	unreachableURL := unreachable.URL
	unreachable.Close()

	for _, tc := range []struct {
		name   string
		hub    func(t *testing.T)
		reason string
	}{
		{
			name: "hub unreachable",
			hub: func(t *testing.T) {
				t.Cleanup(viper.Reset)
				viper.Set("hub-url", unreachableURL)
			},
			reason: "hub discovery",
		},
		{
			name:   "hub advertises no issuer",
			hub:    func(t *testing.T) { logoutHub(t, "") },
			reason: "does not advertise an OIDC issuer",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := seedCredentials(t, logoutHubIssuer, logoutOtherIssuer)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			tc.hub(t)

			out, err := runLogoutCmd(t)
			if err == nil {
				t.Fatalf("expected logout to fail, got output %q", out)
			}
			for _, want := range []string{tc.reason, "pvtr logout --all"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error missing %q: %v", want, err)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("expected the credential store to be left alone: %v", err)
			}
			if string(after) != string(before) {
				t.Errorf("credential store changed:\n%s", after)
			}
		})
	}
}

func TestLogout_AllForgetsEverythingWithoutTheHub(t *testing.T) {
	path := seedCredentials(t, logoutHubIssuer, logoutOtherIssuer)
	t.Cleanup(viper.Reset)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("logout --all contacted the hub: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(hub.Close)
	viper.Set("hub-url", hub.URL)

	out, err := runLogoutCmd(t, "--all")
	if err != nil {
		t.Fatalf("logout --all: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected the credential store to be removed, stat = %v", err)
	}
	for _, want := range []string{"Forgot every stored pvtr credential", path, "Logged out."} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestLogout_AllWithNothingStored(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	out, err := runLogoutCmd(t, "--all")
	if err != nil || !strings.Contains(out, "Logged out.") {
		t.Errorf("logout --all with no stored credentials: out=%q err=%v", out, err)
	}
}

func TestLogoutCmd_OutputAndFlushErrors(t *testing.T) {
	writeErr := errors.New("broken pipe")
	flushErr := errors.New("output unavailable")
	for _, tc := range []struct {
		name     string
		args     []string
		writeErr error
		flushErr error
		wantErr  error
	}{
		{"logout write fails", nil, writeErr, nil, writeErr},
		{"logout flush fails", nil, nil, flushErr, flushErr},
		{"logout --all write fails", []string{"--all"}, writeErr, nil, writeErr},
		{"logout --all flush fails", []string{"--all"}, nil, flushErr, flushErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedCredentials(t, logoutHubIssuer)
			logoutHub(t, logoutHubIssuer)
			w := &verifyBufWriter{writeErr: tc.writeErr, flushErr: tc.flushErr}
			cmd := GetLogoutCmd(func() Writer { return w })
			cmd.SetArgs(tc.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			err := cmd.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if ExitCode(err) != InternalError {
				t.Errorf("exit = %d, want %d (InternalError)", ExitCode(err), InternalError)
			}
			if w.flushes != 1 {
				t.Errorf("flushes = %d, want 1", w.flushes)
			}
		})
	}
}

func TestLogoutCmd_PreservesErrorWhenFlushFails(t *testing.T) {
	seedCredentials(t, logoutHubIssuer)
	logoutHub(t, logoutHubIssuer)
	t.Cleanup(func() { configload.Record(nil) })
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	flushErr := errors.New("output unavailable")
	w := &verifyBufWriter{flushErr: flushErr}
	cmd := GetLogoutCmd(func() Writer { return w })
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.Execute()
	if !errors.Is(err, loadErr) || errors.Is(err, flushErr) {
		t.Fatalf("error = %v, want original loadErr without flushErr", err)
	}
	if w.flushes != 1 {
		t.Errorf("flushes = %d, want 1", w.flushes)
	}
}
