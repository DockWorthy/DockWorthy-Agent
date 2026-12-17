package redact

import (
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	// Each input holds the marker "hunter2hunter2hunter2" where the secret is.
	const s = "hunter2hunter2hunter2"
	for _, in := range []string{
		"Authorization: Bearer " + s,
		"token ghp_" + s,
		"key sk-" + s,
		"PASSWORD=" + s,
		`{"api_key": "` + s + `"}`,
		"AWS_SECRET_ACCESS_KEY=" + s,
		"dsn postgres://app:" + s + "@db:5432/x",
		"https://discord.com/api/webhooks/1/" + s,
		"https://x.logic.azure.com:443/workflows/1?sig=" + s,
		"-----BEGIN RSA PRIVATE KEY-----\n" + s + "\n-----END RSA PRIVATE KEY-----",
	} {
		if out := String(in); strings.Contains(out, s) {
			t.Errorf("secret survived: %q -> %q", in, out)
		}
	}
}

func TestKeepsOrdinaryText(t *testing.T) {
	const in = "KeyError: 'DB_POOL_SIZE' at http://localhost:8080/health"
	if out := String(in); out != in {
		t.Errorf("changed ordinary text: %q", out)
	}
}
