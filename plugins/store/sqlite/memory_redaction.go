package sqlite

import "github.com/thkx/loom/kernel/security"

// redactMemoryPayload creates the search-only projection while keeping raw
// session event payloads untouched for replay and provenance.
func redactMemoryPayload(raw string) string {
	return security.RedactMemoryPayload(raw)
}
