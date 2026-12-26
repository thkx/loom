package memoryeval

import "fmt"

// EvidenceIdentity is the authoritative source kind and workspace returned by
// a caller-owned local corpus adapter.
type EvidenceIdentity struct {
	Kind        EvidenceKind
	WorkspaceID string
}

// EvidenceLookup resolves a typed synthetic alias against the caller's local
// corpus. It must not expose source payloads to the evaluator.
type EvidenceLookup func(ref EvidenceRef) (EvidenceIdentity, bool)

// ValidateLabelWorkspace verifies that every labelled evidence reference
// exists with the declared kind in the declared workspace.
func ValidateLabelWorkspace(query Query, lookup EvidenceLookup) error {
	if err := ValidateQuery(query); err != nil {
		return err
	}
	if lookup == nil {
		return fmt.Errorf("evidence lookup is required")
	}
	refs := make([]EvidenceRef, 0, len(query.RelevantEvidence)+len(query.PartiallyRelevantEvidence)+len(query.HardNegativeEvidence))
	refs = append(refs, query.RelevantEvidence...)
	refs = append(refs, query.PartiallyRelevantEvidence...)
	refs = append(refs, query.HardNegativeEvidence...)
	for _, ref := range refs {
		actual, found := lookup(ref)
		if !found {
			return fmt.Errorf("labelled %s evidence %q does not exist in the local corpus", ref.Kind, ref.ID)
		}
		if actual.Kind != ref.Kind {
			return fmt.Errorf("labelled evidence %q has kind %q; authoritative kind is %q", ref.ID, ref.Kind, actual.Kind)
		}
		if actual.WorkspaceID != query.WorkspaceID {
			return fmt.Errorf("labelled evidence %q belongs to workspace %q, not declared workspace %q",
				ref.ID, actual.WorkspaceID, query.WorkspaceID)
		}
	}
	return nil
}
