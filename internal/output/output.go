package output

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

type Envelope struct {
	OK    bool       `json:"ok"`
	Data  any        `json:"data,omitempty"`
	Error *ErrorInfo `json:"error,omitempty"`
}

type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var (
	authorizationLike = regexp.MustCompile(`(?i)(authorization)(["':=\s]+)((?:bearer|basic)\s+)?([^"',\s]+)`)
	tokenLike         = regexp.MustCompile(`(?i)(xi-api-key|api[_-]?key|token)(["':=\s]+)([^"',\s]+)`)
)

func JSONSuccess(w io.Writer, data any) error {
	return writeJSON(w, Envelope{OK: true, Data: data})
}

func JSONError(w io.Writer, err error) error {
	return JSONErrorWithSecrets(w, err)
}

func JSONErrorWithSecrets(w io.Writer, err error, secrets ...string) error {
	return writeJSON(w, Envelope{
		OK: false,
		Error: &ErrorInfo{
			Code:    apperr.Code(err),
			Message: RedactSecrets(apperr.Message(err), secrets...),
		},
	})
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func HumanError(w io.Writer, err error) {
	HumanErrorWithSecrets(w, err)
}

func HumanErrorWithSecrets(w io.Writer, err error, secrets ...string) {
	fmt.Fprintf(w, "Error: %s\n", RedactSecrets(apperr.Message(err), secrets...))
}

func Redact(s string) string {
	if s == "" {
		return s
	}
	redacted := authorizationLike.ReplaceAllString(s, `$1$2$3[REDACTED]`)
	redacted = tokenLike.ReplaceAllString(redacted, `$1$2[REDACTED]`)
	if len(redacted) > 4096 {
		return strings.TrimSpace(redacted[:4096]) + "..."
	}
	return redacted
}

func RedactSecrets(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret = strings.TrimSpace(secret); secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return Redact(s)
}

// SanitizeResponse redacts credential fields and known secret values from an
// API response. Valid JSON is returned as compact JSON; non-JSON remains text.
func SanitizeResponse(data []byte, secrets ...string) ([]byte, bool) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return []byte(RedactSecrets(string(data), secrets...)), false
	}
	value = sanitizeValue(value, secrets)
	sanitized, err := json.Marshal(value)
	if err != nil {
		return []byte(RedactSecrets(string(data), secrets...)), false
	}
	return sanitized, true
}

func sanitizeValue(value any, secrets []string) any {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if sensitiveField(key) {
				value[key] = "[REDACTED]"
			} else {
				value[key] = sanitizeValue(child, secrets)
			}
		}
		return value
	case []any:
		for i, child := range value {
			value[i] = sanitizeValue(child, secrets)
		}
		return value
	case string:
		return RedactSecrets(value, secrets...)
	default:
		return value
	}
}

func sensitiveField(key string) bool {
	key = strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	return key == "authorization" || key == "api_key" || key == "apikey" || key == "xi_api_key" || key == "token" || strings.HasSuffix(key, "_token")
}
