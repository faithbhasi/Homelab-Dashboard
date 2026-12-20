package jobs

import "regexp"

// Redact removes what must never be stored in a job log or shown on a screen: passwords, tokens and keys that a
// command line or a tool's output happened to print. It is applied when a line is stored and again when it is sent.
var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[private key removed]"},
	{regexp.MustCompile(`(?i)\b(authorization:\s*(?:bearer|basic|token)\s+)\S+`), "${1}[removed]"},
	{regexp.MustCompile(`(?i)\b(password|passwd|passphrase|secret|token|api[_-]?key|apikey|auth)(\s*[=:]\s*|\s+)("[^"]*"|'[^']*'|[^\s"',;&]+)`), "${1}${2}[removed]"},
	{regexp.MustCompile(`(?i)(--(?:password|passphrase|token|secret|api-key)(?:=|\s+))\S+`), "${1}[removed]"},
	{regexp.MustCompile(`(?i)(://[^/\s:@]+:)[^/\s@]+@`), "${1}[removed]@"},
}

func Redact(line string) string {
	for _, r := range redactions {
		line = r.re.ReplaceAllString(line, r.with)
	}
	return line
}
