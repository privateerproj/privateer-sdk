package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	clientauth "github.com/gemaraproj/grc-store-clientkit/auth"
)

// storeUnder builds the store pvtrApp resolves to under an XDG root, so a test
// can seed credentials the wrappers will find. It asserts the path so that a
// change in where grc-store-clientkit places an App's file fails here.
func storeUnder(t *testing.T, xdgRoot string) *clientauth.Store {
	t.Helper()
	s, err := clientauth.NewDefaultStore(pvtrApp)
	if err != nil {
		t.Fatalf("NewDefaultStore: %v", err)
	}
	if want := filepath.Join(xdgRoot, "pvtr", "credentials.json"); s.Path != want {
		t.Fatalf("credential store at %s, want %s", s.Path, want)
	}
	return s
}

// BearerToken resolution order: PVTR_TOKEN wins over the store; with neither,
// the error names both sources and points at `pvtr login`.
func TestBearerToken_ResolutionOrder(t *testing.T) {
	// Point the store at an empty temp dir so a real ~/.local store can't
	// interfere with either case.
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	// 1. PVTR_TOKEN set → returned verbatim, no store touched.
	t.Setenv(pvtrApp.TokenEnv, "ci-oidc-token")
	tok, err := BearerToken(context.Background(), "https://issuer", "pvtr-cli")
	if err != nil {
		t.Fatalf("with PVTR_TOKEN set: %v", err)
	}
	if tok != "ci-oidc-token" {
		t.Errorf("PVTR_TOKEN should win, got %q", tok)
	}

	// 2. Neither → an actionable error, not a bare "not found".
	t.Setenv(pvtrApp.TokenEnv, "")
	_, err = BearerToken(context.Background(), "https://issuer", "pvtr-cli")
	var noTok *clientauth.ErrNoToken
	if !errors.As(err, &noTok) {
		t.Fatalf("expected *ErrNoToken, got %v", err)
	}
	// The hint must name pvtr, not grcli, and must not offer a --token flag:
	// the shared message names one, but pvtr registers no such flag.
	msg := err.Error()
	if !strings.Contains(msg, "pvtr login") || !strings.Contains(msg, "PVTR_TOKEN") {
		t.Errorf("error should name pvtr and PVTR_TOKEN, got: %v", err)
	}
	if strings.Contains(msg, "--token") {
		t.Errorf("error offers a --token flag pvtr does not have, got: %v", err)
	}
}

// When the credential store cannot be located at all, the message must name that
// cause and nothing else: an issuer WAS supplied here, so blaming a missing one
// sends the user at a fix they cannot apply. BearerToken hands the store failure
// to Resolve for exactly this; the assertion below is what makes that wiring
// load-bearing rather than decorative.
func TestBearerToken_StoreNotLocatableLeadsWithTheRealCause(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("HOME/XDG_DATA_HOME are not how the store is located on Windows")
	}
	// Both unset: clientkit falls back to os.UserHomeDir, which then fails.
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv(pvtrApp.TokenEnv, "")

	_, err := BearerToken(context.Background(), "https://issuer", "pvtr-cli")
	var noTok *clientauth.ErrNoToken
	if !errors.As(err, &noTok) {
		t.Fatalf("the shared sentinel must stay matchable through the wrap, got %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "the credential store could not be located") {
		t.Errorf("error should name the store failure, got: %v", err)
	}
	if strings.Contains(msg, "no OIDC issuer") || strings.Contains(msg, "advertises oidc_issuer") {
		t.Errorf("an issuer was supplied; the error must not blame a missing one, got: %v", err)
	}
}

// Login's success path: a completed device flow must persist credentials to
// pvtr's own store and return the canonical issuer, and Logout must remove them.
// clientkit covers its own internals; this pins the wiring, so a clientkit patch
// release that regressed either one fails here rather than in a user's publish.
func TestLogin_PersistsCredentialsAndLogoutRemovesThem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`,
				"http://"+r.Host, "http://"+r.Host, "http://"+r.Host)
		case "/device":
			_, _ = fmt.Fprint(w, `{"device_code":"dc","user_code":"UC","verification_uri":"https://example.test/device","expires_in":60,"interval":1}`)
		case "/token":
			_, _ = fmt.Fprint(w, `{"access_token":"fresh-token","token_type":"Bearer","expires_in":3600,"refresh_token":"r"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv(pvtrApp.TokenEnv, "")

	issuer, err := Login(context.Background(), srv.URL, "pvtr-cli", io.Discard)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := os.Stat(storeUnder(t, dir).Path); err != nil {
		t.Fatalf("Login did not write pvtr's credential file: %v", err)
	}
	// What Login stored must be what BearerToken then resolves, with no network.
	tok, err := BearerToken(context.Background(), issuer, "pvtr-cli")
	if err != nil || tok != "fresh-token" {
		t.Fatalf("after Login, BearerToken = %q, %v; want \"fresh-token\", nil", tok, err)
	}

	if err := Logout(issuer); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := BearerToken(context.Background(), issuer, "pvtr-cli"); err == nil {
		t.Error("BearerToken should fail once Logout has removed the credentials")
	}
}

// Login appends pvtr's own hint to the shared expired-device-code sentinel.
// That wrapping is the only pvtr-specific branch left in the login path.
func TestLogin_ExpiredDeviceCodeNamesPvtr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`,
				"http://"+r.Host, "http://"+r.Host, "http://"+r.Host)
		case "/device":
			// interval 1 is the floor: clientkit clamps 0 to RFC 8628's 5s default.
			_, _ = fmt.Fprint(w, `{"device_code":"dc","user_code":"UC","verification_uri":"https://example.test/device","expires_in":60,"interval":1}`)
		case "/token":
			_, _ = fmt.Fprint(w, `{"error":"expired_token"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, err := Login(context.Background(), srv.URL, "pvtr-cli", io.Discard)
	if !errors.Is(err, clientauth.ErrExpiredDeviceCode) {
		t.Fatalf("expected ErrExpiredDeviceCode, got %v", err)
	}
	if !strings.Contains(err.Error(), "pvtr login") {
		t.Errorf("error should point at `pvtr login`, got: %v", err)
	}
}

// A valid (non-expired) stored credential is returned without any network call.
func TestBearerToken_FromStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv(pvtrApp.TokenEnv, "")

	s := storeUnder(t, dir)
	if err := s.Put(&clientauth.Credentials{
		Issuer:      "https://issuer",
		AccessToken: "stored-token",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := BearerToken(context.Background(), "https://issuer", "pvtr-cli")
	if err != nil {
		t.Fatalf("BearerToken: %v", err)
	}
	if tok != "stored-token" {
		t.Errorf("got %q, want stored-token", tok)
	}
}

// When the store's Put fails after a successful refresh (an unwritable
// directory), BearerToken must still return the refreshed access token: under
// refresh-token rotation the old token is already consumed.
func TestBearerToken_StoreWriteFailureReturnsToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod-based read-only dir test not applicable on Windows")
	}

	// A minimal OIDC server: discovery plus a token endpoint that honors any
	// refresh grant.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`,
				"http://"+r.Host, "http://"+r.Host, "http://"+r.Host)
		case "/token":
			_, _ = fmt.Fprint(w, `{"access_token":"refreshed-token","token_type":"Bearer","expires_in":3600,"refresh_token":"new-refresh"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv(pvtrApp.TokenEnv, "")

	s := storeUnder(t, dir)
	if err := s.Put(&clientauth.Credentials{
		Issuer:       srv.URL,
		AccessToken:  "old-token",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour), // already expired
	}); err != nil {
		t.Fatal(err)
	}

	// Read-only store directory: os.CreateTemp cannot land the refreshed file.
	storeDir := filepath.Dir(s.Path)
	if err := os.Chmod(storeDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(storeDir, 0o700) }) // so TempDir cleanup works

	tok, err := BearerToken(context.Background(), srv.URL, "client-id")
	if err != nil {
		t.Fatalf("BearerToken returned an error despite a valid refreshed token: %v", err)
	}
	if tok != "refreshed-token" {
		t.Errorf("got token %q, want refreshed-token", tok)
	}
}

// LogoutAll removes pvtr's whole credential file, and a store that was never
// written is not an error.
func TestLogoutAll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	s := storeUnder(t, dir)

	if path, err := LogoutAll(); err != nil || path != s.Path {
		t.Fatalf("LogoutAll with no store = (%q, %v), want (%q, nil)", path, err, s.Path)
	}
	for _, iss := range []string{"https://issuer-a", "https://issuer-b"} {
		if err := s.Put(&clientauth.Credentials{Issuer: iss, AccessToken: "t", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	if _, err := LogoutAll(); err != nil {
		t.Fatalf("LogoutAll: %v", err)
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Errorf("expected %s to be removed, stat = %v", s.Path, err)
	}
	for _, iss := range []string{"https://issuer-a", "https://issuer-b"} {
		if _, err := s.Get(iss); !errors.Is(err, clientauth.ErrNoCredentials) {
			t.Errorf("Get(%s) after LogoutAll = %v, want ErrNoCredentials", iss, err)
		}
	}
}

type failingPromptWriter struct {
	writeErr error
	flushErr error
	flushes  int
}

func (w *failingPromptWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *failingPromptWriter) Flush() error {
	w.flushes++
	return w.flushErr
}

func TestLogin_FailsBeforePollingWhenPromptOutputFails(t *testing.T) {
	writeErr := errors.New("broken pipe")
	flushErr := errors.New("flush failed")

	for _, tc := range []struct {
		name     string
		writeErr error
		flushErr error
		wantErr  error
	}{
		{"prompt write fails", writeErr, nil, writeErr},
		{"prompt flush fails", nil, flushErr, flushErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			polled := false
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/.well-known/openid-configuration":
					_, _ = fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`, srv.URL, srv.URL, srv.URL)
				case "/device":
					_, _ = io.WriteString(w, `{"device_code":"dev","user_code":"ABCD-EFGH","verification_uri":"https://auth.example/verify","expires_in":60,"interval":1}`)
				case "/token":
					polled = true
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"expired_token"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			pw := &failingPromptWriter{writeErr: tc.writeErr, flushErr: tc.flushErr}
			_, err := Login(ctx, srv.URL, "pvtr-cli", pw)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Login error = %v, want %v", err, tc.wantErr)
			}
			if polled {
				t.Error("Login polled token endpoint even though user never received prompt")
			}
		})
	}
}
