// Package redact removes common secrets from log text. It is best effort.
package redact

import "regexp"

const mask = "[REDACTED]"

var rules = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), mask},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`), "$1 " + mask},
	{regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,})`), mask},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), mask},
	{regexp.MustCompile(`\bdw_host_[A-Za-z0-9_-]{8,}`), mask},
	{regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), mask},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`), mask},
	{regexp.MustCompile(`(discord(?:app)?\.com/api/webhooks/|hooks\.slack\.com/services/)\S+`), "${1}" + mask},
	// Teams workflow webhooks carry their key in the query string.
	{regexp.MustCompile(`(logic\.azure\.com|powerplatform\.com)(:443)?/\S+`), "${1}/" + mask},
	// user:password@host in connection strings.
	{regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*:)[^\s/]+@`), "${1}" + mask + "@"},
	// PASSWORD=..., "api_key": "...", AWS_SECRET_ACCESS_KEY: ... and similar.
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)[A-Za-z0-9_.-]*["']?\s*[=:]\s*)("[^"\n]*"|'[^'\n]*'|[^\s,;&]+)`), "${1}" + mask},
}

// String returns s with recognised secrets masked.
func String(s string) string {
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}
