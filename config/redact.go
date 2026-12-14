package config

import "strings"

// redacted replaces a value that must not be written to a log.
const redacted = "REDACTED"

// sensitivePatterns mark a var as a credential when its name contains one. Names
// are compared in lower case without "_", "-" and ".", so api_key, api-key and
// apiKey are one name.
var sensitivePatterns = []string{
	"token", "auth", "password", "passwd", "passphrase", "secret", "credential", "cookie",
	"apikey", "accesskey", "privatekey", "signingkey", "clientkey", "connectionstring",
}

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
	name := nameSeparators.Replace(strings.ToLower(key))
	for _, pattern := range sensitivePatterns {
		if strings.Contains(name, pattern) {
			return true
		}
	}
	return false
}
