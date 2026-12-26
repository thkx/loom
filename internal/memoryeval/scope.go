package memoryeval

import "fmt"

// EventWorkspaceLookup resolves a synthetic event alias against the caller's
// local corpus and returns its authoritative workspace. Implementations should
// not expose source payloads to the evaluator.
type EventWorkspaceLookup func(eventID string) (workspaceID string, found bool)

// ValidateLabelWorkspace verifies that every labelled event exists in the
// declared workspace. This is intentionally a callback so the evaluator does
// not depend on SQLite or any particular local corpus format.
func ValidateLabelWorkspace(query Query, lookup EventWorkspaceLookup) error {
	if err := ValidateQuery(query); err != nil {
		return err
	}
	if lookup == nil {
		return fmt.Errorf("event workspace lookup is required")
	}
	ids := make([]string, 0, len(query.RelevantEventIDs)+len(query.PartiallyRelevantEventIDs)+len(query.HardNegativeEventIDs))
	ids = append(ids, query.RelevantEventIDs...)
	ids = append(ids, query.PartiallyRelevantEventIDs...)
	ids = append(ids, query.HardNegativeEventIDs...)
	for _, id := range ids {
		workspaceID, found := lookup(id)
		if !found {
			return fmt.Errorf("labelled event %q does not exist in the local corpus", id)
		}
		if workspaceID != query.WorkspaceID {
			return fmt.Errorf("labelled event %q belongs to workspace %q, not declared workspace %q",
				id, workspaceID, query.WorkspaceID)
		}
	}
	return nil
}
