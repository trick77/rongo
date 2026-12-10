package redact

import (
	"regexp"
	"strings"
)

// secretKeyName is a key that ends in a secret's name. Ends, not contains:
// max_tokens and token_count are usage numbers, token_env names a variable.
var secretKeyName = regexp.MustCompile(`(?i)^[\w-]*(?:password|passwd|passphrase|passwort|secret|token|apikey|api_key|api-key|credential|accesskey|access_key)$`)

// SecretKey reports whether a structured field's value is a credential by
// its key alone: the last dot-separated segment ends in a secret's name.
func SecretKey(key string) bool {
	return secretKeyName.MatchString(key[strings.LastIndex(key, ".")+1:])
}

// Text is free text (a log message, an error) with every credential replaced
// by Marker: URL userinfo (scheme and host kept), a value under a key naming
// a secret, and the shapes recognisable anywhere in a line. For text that
// leaves the process, such as the stored server log; files go through Redact.
func Text(s string) string {
	s = urlCredentials.ReplaceAllLiteralString(s, "://"+Marker+"@")
	s = inlineKeyed.ReplaceAllString(s, "${1}${2}${3}${4}${5}"+Marker)
	s = inlineShapes.ReplaceAllLiteralString(s, Marker)
	for _, re := range secretPatterns {
		s = re.ReplaceAllLiteralString(s, Marker)
	}
	return s
}
