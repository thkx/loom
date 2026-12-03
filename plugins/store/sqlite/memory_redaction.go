package sqlite

import (
	"encoding/json"
	"regexp"
	"strings"
)

const redactedMemoryValue = "[REDACTED]"

var memorySecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)\b(sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
	regexp.MustCompile(`(?i)\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|authorization|private[_-]?key)\s*[:=]\s*["']?[^\s,"'};]+["']?`),
}

// redactMemoryPayload creates a search-only projection. It never modifies the
// authoritative session_events payload. Structured secret fields are removed
// recursively; common credential formats embedded in free text are masked too.
func redactMemoryPayload(raw string) string {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err == nil {
		value = redactMemoryValue(value)
		if encoded, err := json.Marshal(value); err == nil {
			return redactMemoryText(string(encoded))
		}
	}
	// Invalid/legacy JSON must not bypass the search projection's text filters.
	return redactMemoryText(raw)
}

func redactMemoryValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if isSensitiveMemoryKey(key) {
				out[key] = redactedMemoryValue
				continue
			}
			out[key] = redactMemoryValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = redactMemoryValue(item)
		}
		return out
	case string:
		return redactMemoryText(v)
	default:
		return value
	}
}

func isSensitiveMemoryKey(key string) bool {
	key = strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(key))
	for _, marker := range []string{"apikey", "accesstoken", "refreshtoken", "clientsecret", "password", "passwd", "authorization", "privatekey", "credential", "secret"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

func redactMemoryText(value string) string {
	for _, pattern := range memorySecretPatterns {
		value = pattern.ReplaceAllString(value, redactedMemoryValue)
	}
	return value
}
