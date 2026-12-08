package eventlog

import "strings"

// JobIDFromSessionID returns the owning job ID encoded in a session ID.
//
// Root sessions use the job ID directly. DAG child sessions use
// "<job-id>:<step-id>"; only the first colon is a separator because step IDs
// are opaque and may themselves contain colons. Callers remain responsible
// for rejecting an empty session ID or an empty owning job ID.
func JobIDFromSessionID(sessionID string) string {
	jobID, _, hasStep := strings.Cut(sessionID, ":")
	if hasStep {
		return jobID
	}
	return sessionID
}
