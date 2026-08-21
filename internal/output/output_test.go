package output

import (
	"encoding/json"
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

func TestSanitizeResponseRedactsFieldsAndKnownSecrets(t *testing.T) {
	raw := []byte(`{"xi_api_key":"returned-key","nested":{"access_token":"token-value","message":"rejected exact-secret"}}`)
	got, isJSON := SanitizeResponse(raw, "exact-secret")
	if !isJSON || !json.Valid(got) {
		t.Fatalf("SanitizeResponse() = %q, %v", got, isJSON)
	}
	for _, secret := range []string{"returned-key", "token-value", "exact-secret"} {
		if strings.Contains(string(got), secret) {
			t.Fatalf("SanitizeResponse() leaked %q: %s", secret, got)
		}
	}
}

func TestSanitizeResponseRedactsKnownSecretInText(t *testing.T) {
	got, isJSON := SanitizeResponse([]byte("credential rejected: exact-secret"), "exact-secret")
	if isJSON || string(got) != "credential rejected: [REDACTED]" {
		t.Fatalf("SanitizeResponse() = %q, %v", got, isJSON)
	}
}
