package security

import (
	"strings"
	"testing"
)

func TestRedactMemoryPayloadNormalizesSensitiveKeys(t *testing.T) {
	input := `{"api_key":"key-secret","refresh-token":"refresh-secret","clientSecret":"client-secret","token_value":"token-secret","x-token-value":"header-token-secret","Cookie":"session-cookie-secret","safe":"visible","nested":{"private_key":"private-secret"}}`
	got := RedactMemoryPayload(input)

	for _, secret := range []string{"key-secret", "refresh-secret", "client-secret", "token-secret", "header-token-secret", "session-cookie-secret", "private-secret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted payload contains %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "visible") {
		t.Fatalf("redaction removed non-sensitive value: %s", got)
	}
	if strings.Count(got, RedactedValue) != 7 {
		t.Fatalf("expected seven redacted values, got %s", got)
	}
}

func TestRedactMemoryPayloadRedactsSensitiveAssignmentsInPlainText(t *testing.T) {
	for _, tc := range []struct {
		name, input, secret string
	}{
		{"cookie", "tool output: cookie=plain-cookie-secret", "plain-cookie-secret"},
		{"token", "tool output: token=plain-token-secret", "plain-token-secret"},
		{"header token", "tool output: x-token: header-token-secret", "header-token-secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactMemoryPayload(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("plain-text payload contains secret %q: %s", tc.secret, got)
			}
		})
	}
}

func BenchmarkRedactMemoryPayload(b *testing.B) {
	payload := `{"api_key":"secret-value","refresh-token":"refresh-value","safe":"ordinary text","nested":{"private_key":"private-value"}}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = RedactMemoryPayload(payload)
	}
}
