package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestRedactURL_DepthLimit(t *testing.T) {
	deep := "https://h/?a=https://h/?a=https://h/?a=https://bot:s3cret@b"
	if got := redactURL(deep); strings.Contains(got, "s3cret") {
		t.Errorf("deeply nested secret leaked: %q", got)
	}
	big := "https://h/#x="
	for i := 0; i < 40; i++ {
		big = "https://h/#x=" + big
	}
	if n := len(redactURL(big)); n > 4*len(big) {
		t.Errorf("output grew to %d bytes from %d", n, len(big))
	}
}

func TestRedactURL_NoLeak(t *testing.T) {
	names := []string{"code", "token", "access_token", "client_secret", "jwt", "session", "session_id", "JSESSIONID", "password", "key", "sig"}
	var inputs []string
	for _, n := range names {
		inputs = append(inputs,
			"https://h/cb?"+n+"=s3cret",
			"https://h/cb?redirect_uri=https://x&"+n+"=s3cret",
			"https://h/cb?redirect_uri=https://bot:s3cret@x&"+n+"=s3cret&state=a,b c",
			"https://h/#"+n+"=s3cret",
			"https://h/#/cb?"+n+"=s3cret",
			"https://h/#"+n+"=s3cret?foo=bar",
			"https://h?x=https%3A%2F%2Fbot%3As3cret%40b&"+n+"=s3cret",
		)
	}
	inputs = append(inputs,
		"https://bot:s3cret@host/r",
		"https://proxy/https://bot:s3cret@b/r",
		"https://a/p,https://bot:s3cret@b/r",
		"https://a https://bot:s3cret@b",
		"https://h/cb?next=https%253A%252F%252Fbot%253As3cret%2540b%252F",
		"https://h/?a=https://h/?a=https://h/?a=https://bot:s3cret@b",
		"https://h:bad/#token=s3cret",
		"https://a https://b/#token=s3cret",
	)
	for _, in := range inputs {
		if out := redactURL(in); strings.Contains(out, "s3cret") {
			t.Errorf("secret leaked: redactURL(%q) = %q", in, out)
		}
	}
}

func TestIsSensitiveKey_CredentialNames(t *testing.T) {
	for _, key := range []string{
		"passwd", "db_passwd", "ssh_passphrase",
		"credentials", "gcp_credential_json",
		"cookie", "session_cookie",
		"private_key", "PrivateKey", "private-key", "tls.private.key",
		"signing_key", "client_key", "access_key_id",
		"api-key", "Api.Key",
		"connection_string", "connectionString",
	} {
		if !isSensitiveKey(key) {
			t.Errorf("%q holds a credential and must be redacted", key)
		}
	}
}

// Redacting ordinary settings would make a trace log useless.
func TestIsSensitiveKey_OrdinaryNames(t *testing.T) {
	for _, key := range []string{
		"owner", "repo", "region", "primary_key_name", "keyvault", "public_key",
		"key", "string_connection", "pass_rate", "private", "signing",
	} {
		if isSensitiveKey(key) {
			t.Errorf("%q is not a credential", key)
		}
	}
}

// A sensitive name covers everything under it, however it is shaped.
func TestSanitizeVars_RedactsWholeSubtrees(t *testing.T) {
	got := sanitizeVars(map[string]interface{}{
		"credentials": map[string]interface{}{"user": "a", "value": "s3cret"},
		"nested":      map[string]interface{}{"list": []interface{}{map[string]interface{}{"private-key": "s3cret", "name": "n"}}},
	})

	want := map[string]interface{}{
		"credentials": redacted,
		"nested":      map[string]interface{}{"list": []interface{}{map[string]interface{}{"private-key": redacted, "name": "n"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestIsSensitiveKey_ShortWords(t *testing.T) {
	for key, want := range map[string]bool{
		"pat": true, "github_pat": true, "githubPat": true, "PAT": true, "ado-pat": true,
		"db.pwd": true, "smtp_pass": true, "userPass": true,
		"path": false, "repo_path": false, "pattern": false, "compat": false,
		"patch_level": false, "bypass": false, "passed": false, "compass": false,
		"pass_rate": false, "pass_threshold": false,
		// As viper delivers camel case keys from a config file.
		"githubpat": true, "adopat": true, "smtppass": true, "dbpwd": true, "db_githubpat": true,
		"enablebypass": false, "repocompat": false,
	} {
		if got := isSensitiveKey(key); got != want {
			t.Errorf("isSensitiveKey(%q) = %t, want %t", key, got, want)
		}
	}
}

func TestNameWords(t *testing.T) {
	for key, want := range map[string][]string{
		"github_pat": {"github", "pat"},
		"githubPat":  {"github", "pat"},
		"a-b.c_d":    {"a", "b", "c", "d"},
		"PAT":        {"pat"},
		"__leading":  {"leading"},
	} {
		if got := nameWords(key); !reflect.DeepEqual(got, want) {
			t.Errorf("nameWords(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestRedactURL(t *testing.T) {
	for name, tc := range map[string]struct{ value, want string }{
		"user and password":         {"https://bot:s3cret@example.com/r.git", "https://REDACTED@example.com/r.git"},
		"token as the user":         {"https://s3cret@github.com/o/r", "https://REDACTED@github.com/o/r"},
		"another scheme":            {"postgres://app:s3cret@db:5432/x", "postgres://REDACTED@db:5432/x"},
		"token parameter":           {"https://h/p?access_token=s3cret&page=2", "https://h/p?access_token=REDACTED&page=2"},
		"Azure SAS":                 {"https://a.blob.core.windows.net/c?sv=1&sig=s3cret", "https://a.blob.core.windows.net/c?sig=REDACTED&sv=1"},
		"S3 signature":              {"https://b.s3.amazonaws.com/k?X-Amz-Signature=s3cret", "https://b.s3.amazonaws.com/k?X-Amz-Signature=REDACTED"},
		"unparsable":                {"https://bot:s3cret@exa mple.com", redacted},
		"unparsable, query":         {"https://exa mple.com/p?access_token=s3cret", redacted},
		"bad escape, query":         {"https://example.com/%zz?access_token=s3cret", redacted},
		"semicolon in query":        {"https://api.example.com/v1?foo=1;access_token=s3cret", "https://api.example.com/v1?REDACTED"},
		"semicolon in value":        {"https://api.example.com/v1?password=p@ss;word", "https://api.example.com/v1?REDACTED"},
		"bad escape in query":       {"https://api.example.com/v1?access_token=ghp_100%real", "https://api.example.com/v1?REDACTED"},
		"user and unparsable query": {"https://bot:s3cret@api.example.com/v1?foo=1;access_token=s3cret", "https://REDACTED@api.example.com/v1?REDACTED"},

		"fragment token":       {"https://h/cb#access_token=s3cret", "https://h/cb#access_token=REDACTED"},
		"fragment with state":  {"https://h/cb#access_token=s3cret&state=x", "https://h/cb#access_token=REDACTED&state=x"},
		"nested url in query":  {"https://h/auth?redirect=https://bot:s3cret@evil.example/r", "https://h/auth?redirect=https%3A%2F%2FREDACTED%40evil.example%2Fr"},
		"api key parameter":    {"https://maps.example.com/api?key=AIzaSECRET&zoom=3", "https://maps.example.com/api?key=REDACTED&zoom=3"},
		"oauth code parameter": {"https://h/oauth?code=abc123&scope=read", "https://h/oauth?code=REDACTED&scope=read"},
		"jwt and session":      {"https://h/s?jwt=xxx.yyy.zzz&session=sess123", "https://h/s?jwt=REDACTED&session=REDACTED"},

		"comma list":                {"https://a/p,https://bot:s3cret@b/r", "https://a/p,https://REDACTED@b/r"},
		"space list":                {"https://a https://bot:s3cret@b", redacted},
		"url in path":               {"https://proxy/https://bot:s3cret@b/r", "https://proxy/https://REDACTED@b/r"},
		"param after nested url":    {"https://h/auth?redirect_uri=https://x&client_secret=s3cret&code=s3cret", "https://h/auth?client_secret=REDACTED&code=REDACTED&redirect_uri=https%3A%2F%2Fx"},
		"secret after nested creds": {"https://h/auth?redirect_uri=https://bot:s3cret@x&client_secret=s3cret", "https://h/auth?client_secret=REDACTED&redirect_uri=https%3A%2F%2FREDACTED%40x"},
		"comma value with url":      {"https://h?pw=a,b&u=https://c&code=s3cret", "https://h?code=REDACTED&pw=a%2Cb&u=https%3A%2F%2Fc"},
		"token before hash query":   {"https://h/#access_token=s3cret?foo=bar", "https://h/#access_token=REDACTED?foo=bar"},
		"double-encoded nested url": {"https://h/cb?next=https%253A%252F%252Fbot%253As3cret%2540b%252F", "https://h/cb?next=https%3A%2F%2FREDACTED%40b%2F"},
		"hash-routed code":          {"https://h/#/cb?code=s3cret", "https://h/#/cb?code=REDACTED"},
		"hash-routed token":         {"https://h/#/cb?token=s3cret", "https://h/#/cb?token=REDACTED"},
		"encoded amp in fragment":   {"https://h/#token=a%26b", "https://h/#token=REDACTED"},
		"jsessionid":                {"https://h?JSESSIONID=s3cret", "https://h?JSESSIONID=REDACTED"},
		"session_id":                {"https://h?session_id=s3cret", "https://h?session_id=REDACTED"},

		// Left as written.
		"plain fragment":      {"https://example.com/page#section-2", "https://example.com/page#section-2"},
		"plain URL":           {"https://example.com/path?page=2", "https://example.com/path?page=2"},
		"unparsable, no user": {"https://exa mple.com", "https://exa mple.com"},
		"email address":       {"someone@example.com", "someone@example.com"},
		"ordinary text":       {"main", "main"},
	} {
		if got := redactURL(tc.value); got != tc.want {
			t.Errorf("%s: redactURL(%q) = %q, want %q", name, tc.value, got, tc.want)
		}
	}
}
