package config

import (
	"slices"
	"strings"
	"unicode"
)

// redacted replaces a value that must not be written to a log.
const redacted = "REDACTED"

// sensitivePatterns mark a var as a credential when its name contains one. Names
// are compared in lower case without "_", "-" and ".", so api_key, api-key and
// apiKey are one name.
var sensitivePatterns = []string{
	"token", "auth", "password", "passwd", "passphrase", "secret", "credential", "cookie",
	"apikey", "accesskey", "privatekey", "signingkey", "clientkey", "connectionstring",
}

// sensitiveWords mark a var as a credential only when one is the last word of
// its name: github_pat and smtp_pass hold credentials, and path and pass_rate
// do not.
var sensitiveWords = []string{"pat", "pwd", "pass"}

var nameSeparators = strings.NewReplacer("_", "", "-", "", ".", "")

// sanitizeVars returns a copy of vars that is safe to log.
func sanitizeVars(vars map[string]interface{}) map[string]interface{} {
	sanitizedVars := make(map[string]interface{}, len(vars))
	for key, value := range vars {
		sanitizedVars[key] = sanitizeValue(key, value)
	}
	return sanitizedVars
}

// sanitizeValue redacts values under sensitive keys and recurses into nested
// maps and slices, so secrets such as {github: {token: ...}} are redacted at
// any depth instead of only at the top level of the vars map.
func sanitizeValue(key string, value interface{}) interface{} {
	if isSensitiveKey(key) {
		return redacted
	}
	switch typed := value.(type) {
	case map[string]interface{}:
		return sanitizeVars(typed)
	case []interface{}:
		sanitized := make([]interface{}, len(typed))
		for i, elem := range typed {
			sanitized[i] = sanitizeValue(key, elem)
		}
		return sanitized
	default:
		return value
	}
}

func isSensitiveKey(key string) bool {
	if words := nameWords(key); len(words) > 0 && slices.Contains(sensitiveWords, words[len(words)-1]) {
		return true
	}
	name := nameSeparators.Replace(strings.ToLower(key))
	for _, pattern := range sensitivePatterns {
		if strings.Contains(name, pattern) {
			return true
		}
	}
	return false
}

// nameWords splits a var name at "_", "-", "." and where a lower case letter is
// followed by an upper case one, and returns the words in lower case.
func nameWords(key string) []string {
	var spaced strings.Builder
	previousLower := false
	for _, r := range key {
		if previousLower && unicode.IsUpper(r) {
			spaced.WriteRune('_')
		}
		previousLower = unicode.IsLower(r)
		spaced.WriteRune(r)
	}
	return strings.FieldsFunc(strings.ToLower(spaced.String()), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
}
