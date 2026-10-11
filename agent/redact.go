package agent

import "regexp"

const redacted = "[redacted]"

// secrets are credentials as they turn up in command lines, logs and config:
// a provider's key prefix, a bearer token, a key=value whose key says secret,
// and a password in a URL.
var secrets = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`\b(gsk_|re_|sk-|sk_live_|sk_test_|ghp_|gho_|github_pat_|xox[abpr]-|AKIA)[A-Za-z0-9_\-]{8,}`), "${1}" + redacted},
	{regexp.MustCompile(`\b(Bearer\s+)[A-Za-z0-9._~+/\-]{8,}=*`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)\b([A-Za-z0-9_\-]*(?:password|passwd|secret|token|api[_-]?key)[A-Za-z0-9_\-]*"?\s*[=:]\s*"?)[^\s"',;&]+`), "${1}" + redacted},
	{regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`), "${1}" + redacted + "@"},
}

// redact hides credentials in tool output, which goes to the model's provider
// and onto the public dashboard.
func redact(s string) string {
	for _, p := range secrets {
		s = p.re.ReplaceAllString(s, p.with)
	}
	return s
}
