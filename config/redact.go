package config

import (
	"net/url"
	"regexp"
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

// sensitiveWords mark a var as a credential when the last word of its name ends
// in one: github_pat and smtp_pass hold credentials, and path and pass_rate do
// not. The end of the word is matched, not the whole of it, because viper
// lower cases config keys, so githubPat arrives as githubpat.
var sensitiveWords = []string{"pat", "pwd", "pass"}

// ordinaryEndings are words that end in a sensitive word and are not
// credentials.
var ordinaryEndings = []string{"bypass", "compass", "compat"}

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
	case string:
		return redactURL(typed)
	default:
		return value
	}
}

func isSensitiveKey(key string) bool {
	if words := nameWords(key); len(words) > 0 && endsInSensitiveWord(words[len(words)-1]) {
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

func endsInSensitiveWord(word string) bool {
	ends := func(suffix string) bool { return strings.HasSuffix(word, suffix) }
	return slices.ContainsFunc(sensitiveWords, ends) && !slices.ContainsFunc(ordinaryEndings, ends)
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

// redactURL removes the credentials a URL can carry: the user information
// before the host, which is often a token on its own, and the values of query
// parameters that are credentials or signatures. Anything that is not a URL
// with such a part is returned as it is.
func redactURL(value string) string {
	out, _ := redactURLsIn(value, 0)
	return out
}

const maxRedactDepth = 3

var urlStart = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://`)

func redactURLsIn(s string, depth int) (string, bool) {
	if !strings.Contains(s, "://") {
		return s, false
	}
	if depth >= maxRedactDepth {
		return redacted, true
	}
	if strings.Count(s, "://") < 2 {
		r := redactOneURL(s, depth)
		return r, r != s
	}
	locs := urlStart.FindAllStringIndex(s, -1)
	var b strings.Builder
	changed := false
	prev := 0
	for i, loc := range locs {
		start := loc[0]
		end := len(s)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		if j := strings.IndexFunc(s[start:end], func(r rune) bool { return unicode.IsSpace(r) || r == ',' }); j >= 0 {
			end = start + j
		}
		b.WriteString(s[prev:start])
		tok := s[start:end]
		if r := redactOneURL(tok, depth); r != tok {
			changed = true
			b.WriteString(r)
		} else {
			b.WriteString(tok)
		}
		prev = end
	}
	b.WriteString(s[prev:])
	if !changed {
		return s, false
	}
	return b.String(), true
}

func redactOneURL(value string, depth int) string {
	base, frag, hasFrag := strings.Cut(value, "#")
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		// It cannot be taken apart, so it is only safe to log if it has no
		// place for user information or a query.
		if strings.ContainsAny(value, "@?#") {
			return redacted
		}
		return value
	}
	changed := false
	if parsed.User != nil {
		parsed.User = url.User(redacted)
		changed = true
	}
	if parsed.RawQuery != "" {
		if raw, ok := redactParams(parsed.RawQuery, depth); ok {
			parsed.RawQuery = raw
			changed = true
		}
	}
	redactedBase := parsed.String()
	if hasFrag && frag != "" {
		if raw, ok := redactFragment(frag, depth); ok {
			frag = raw
			changed = true
		}
	}
	if !changed {
		return value
	}
	if hasFrag {
		return redactedBase + "#" + frag
	}
	return redactedBase
}

func redactFragment(frag string, depth int) (string, bool) {
	prefix, query := "", frag
	if i := strings.LastIndex(frag, "?"); i >= 0 {
		prefix, query = frag[:i+1], frag[i+1:]
	}
	raw, ok := redactParams(query, depth)
	if !ok {
		return frag, false
	}
	return prefix + raw, true
}

func redactParams(raw string, depth int) (string, bool) {
	params, err := url.ParseQuery(raw)
	if err != nil {
		return redacted, true
	}
	changed := false
	for name, vals := range params {
		for i, v := range vals {
			if isSensitiveURLParam(name) {
				vals[i] = redacted
				changed = true
			} else if r, ok := redactNestedURL(v, depth); ok {
				vals[i] = r
				changed = true
			}
		}
	}
	if !changed {
		return raw, false
	}
	return params.Encode(), true
}

func redactNestedURL(v string, depth int) (string, bool) {
	cur := v
	for i := 0; i <= maxRedactDepth; i++ {
		if strings.Contains(cur, "://") {
			return redactURLsIn(cur, depth+1)
		}
		if !strings.Contains(strings.ToLower(cur), "%3a%2f%2f") {
			return v, false
		}
		dec, err := url.QueryUnescape(cur)
		if err != nil || dec == cur {
			return v, false
		}
		cur = dec
	}
	return v, false
}

var sensitiveURLParams = []string{"key", "code", "jwt"}

func isSensitiveURLParam(name string) bool {
	if isSensitiveKey(name) || isSignatureParameter(name) {
		return true
	}
	n := nameSeparators.Replace(strings.ToLower(name))
	return slices.Contains(sensitiveURLParams, n) || strings.HasSuffix(n, "session") || strings.HasSuffix(n, "sessionid")
}

// isSignatureParameter reports whether name is a query parameter that signs a
// URL, such as sig in an Azure SAS URL or X-Amz-Signature in an S3 one.
func isSignatureParameter(name string) bool {
	lower := strings.ToLower(name)
	return lower == "sig" || strings.HasSuffix(lower, "signature")
}
