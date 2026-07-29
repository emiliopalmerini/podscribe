package output

import (
	"strings"
	"testing"
)

func TestRedactRemovesTokenLikeValues(t *testing.T) {
	input := `request failed: xi-api-key: abc123 authorization BearerSomething api_key="secret" Authorization: Bearer secret-token Authorization: Basic encoded-credentials`
	got := Redact(input)
	for _, secret := range []string{"abc123", "BearerSomething", `api_key="secret"`, "secret-token", "encoded-credentials"} {
		if strings.Contains(got, secret) {
			t.Fatalf("Redact() leaked %q: %q", secret, got)
		}
	}
	if strings.Contains(got, `api_key="[REDACTED]"`) == false {
		t.Fatalf("Redact() leaked secret-like value: %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("Redact() = %q, want redaction marker", got)
	}
}
