package config

import (
	"reflect"
	"testing"
)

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
