package memory

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// MemoryKind describes the durable purpose of a derived memory. It is deliberately
// separate from source-event kinds: one memory may be grounded in several sources.
type MemoryKind string

const (
	MemoryKindPreference MemoryKind = "preference"
	MemoryKindGoal       MemoryKind = "goal"
	MemoryKindConstraint MemoryKind = "constraint"
	MemoryKindDecision   MemoryKind = "decision"
	MemoryKindProcedure  MemoryKind = "procedure"
	MemoryKindLesson     MemoryKind = "lesson"
	MemoryKindFact       MemoryKind = "fact"
)

// MemorySourceKind identifies an authoritative evidence source. Derived memories
// never become their own source of corroboration.
type MemorySourceKind string

const (
	MemorySourceSessionEvent MemorySourceKind = "session_event"
	MemorySourceArtifact     MemorySourceKind = "artifact"
)

// MemorySourceRef is a workspace-bound pointer to immutable evidence. ObservedAt
// may be zero when the source timestamp is genuinely unavailable; it must not be
// fabricated from the time the derived memory was created.
type MemorySourceRef struct {
	WorkspaceID string
	Kind        MemorySourceKind
	ID          string
	ObservedAt  time.Time
}

type DerivedMemoryStatus string

const (
	DerivedMemoryActive               DerivedMemoryStatus = "active"
	DerivedMemoryRetracted            DerivedMemoryStatus = "retracted"
	DerivedMemoryProvenanceIncomplete DerivedMemoryStatus = "provenance_incomplete"
)

// DerivedMemory is a compact interpretation grounded in one or more source
// records. It is not authoritative raw history. Updates create a new record and
// name the previous records in SupersedesIDs; callers must never mutate old rows.
// Supersession is determined by the append-only relationship, not by rewriting the
// status of an older record.
// DerivedMemoryClaim records which authoritative source references support a
// specific, verbatim span in a consolidated memory. This is an auditable
// provenance assertion, not an automated proof that the sources semantically
// entail the claim.
type DerivedMemoryClaim struct {
	ID      string
	Text    string
	Sources []MemorySourceRef
}

type DerivedMemory struct {
	ID            string
	WorkspaceID   string
	Kind          MemoryKind
	Content       string
	Sources       []MemorySourceRef
	// Claims is populated for reviewed semantic consolidations. Legacy/root
	// memories may leave it empty; a consolidation proposal may not.
	Claims        []DerivedMemoryClaim
	SupersedesIDs []string
	Revision      int
	Status        DerivedMemoryStatus
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

var (
	errInvalidDerivedMemory = errors.New("invalid derived memory")
	errIncompatibleMemory   = errors.New("derived memories are not safe to consolidate")
)

// Validate checks the minimum provenance and lifecycle contract. It intentionally
// does not infer confidence, importance, or truth from content or source count.
func (m DerivedMemory) Validate() error {
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.WorkspaceID) == "" ||
		strings.TrimSpace(m.Content) == "" || !validMemoryKind(m.Kind) || m.Revision < 1 {
		return fmt.Errorf("%w: id, workspace, kind, content, and positive revision are required", errInvalidDerivedMemory)
	}
	if m.Status != DerivedMemoryActive && m.Status != DerivedMemoryRetracted &&
		m.Status != DerivedMemoryProvenanceIncomplete {
		return fmt.Errorf("%w: unsupported status %q", errInvalidDerivedMemory, m.Status)
	}
	if m.CreatedAt.IsZero() || m.UpdatedAt.IsZero() || m.UpdatedAt.Before(m.CreatedAt) {
		return fmt.Errorf("%w: valid creation/update timestamps are required", errInvalidDerivedMemory)
	}
	if len(m.Sources) == 0 {
		return fmt.Errorf("%w: at least one authoritative source is required", errInvalidDerivedMemory)
	}
	seenSources := make(map[memorySourceIdentity]struct{}, len(m.Sources))
	for _, source := range m.Sources {
		if source.WorkspaceID != m.WorkspaceID || strings.TrimSpace(source.ID) == "" || !validMemorySourceKind(source.Kind) {
			return fmt.Errorf("%w: source must have the same workspace and a supported kind/id", errInvalidDerivedMemory)
		}
		key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
		if _, exists := seenSources[key]; exists {
			return fmt.Errorf("%w: duplicate source reference %q", errInvalidDerivedMemory, memorySourceKey(source))
		}
		seenSources[key] = struct{}{}
	}
	if len(m.Claims) > 0 {
		claimIDs := make(map[string]struct{}, len(m.Claims))
		claimedSources := make(map[memorySourceIdentity]struct{}, len(m.Sources))
		for _, claim := range m.Claims {
			if strings.TrimSpace(claim.ID) == "" || strings.TrimSpace(claim.Text) == "" || len(claim.Sources) == 0 {
				return fmt.Errorf("%w: each claim requires an ID, text, and at least one source", errInvalidDerivedMemory)
			}
			if _, exists := claimIDs[claim.ID]; exists {
				return fmt.Errorf("%w: duplicate claim ID %q", errInvalidDerivedMemory, claim.ID)
			}
			claimIDs[claim.ID] = struct{}{}
			if !strings.Contains(m.Content, claim.Text) {
				return fmt.Errorf("%w: claim %q is not an exact span of memory content", errInvalidDerivedMemory, claim.ID)
			}
			seenClaimSources := make(map[memorySourceIdentity]struct{}, len(claim.Sources))
			for _, source := range claim.Sources {
				key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
				authoritative := false
				for _, memorySource := range m.Sources {
					if (memorySourceIdentity{kind: memorySource.Kind, workspaceID: memorySource.WorkspaceID, id: memorySource.ID}) == key {
						authoritative = memorySource.ObservedAt.Equal(source.ObservedAt)
						break
					}
				}
				if !authoritative || source.WorkspaceID != m.WorkspaceID || !validMemorySourceKind(source.Kind) {
					return fmt.Errorf("%w: claim %q references a source outside the memory source set", errInvalidDerivedMemory, claim.ID)
				}
				if _, duplicate := seenClaimSources[key]; duplicate {
					return fmt.Errorf("%w: claim %q repeats source %q", errInvalidDerivedMemory, claim.ID, source.ID)
				}
				seenClaimSources[key] = struct{}{}
				claimedSources[key] = struct{}{}
			}
		}
		if len(claimedSources) != len(seenSources) {
			return fmt.Errorf("%w: claim provenance does not cover every authoritative source", errInvalidDerivedMemory)
		}
	}
	seenParents := make(map[string]struct{}, len(m.SupersedesIDs))
	for _, parentID := range m.SupersedesIDs {
		if strings.TrimSpace(parentID) == "" || parentID == m.ID {
			return fmt.Errorf("%w: invalid superseded memory id %q", errInvalidDerivedMemory, parentID)
		}
		if _, exists := seenParents[parentID]; exists {
			return fmt.Errorf("%w: duplicate superseded memory id %q", errInvalidDerivedMemory, parentID)
		}
		seenParents[parentID] = struct{}{}
	}
	return nil
}

// MergeExactDuplicates creates a new append-only derived-memory revision from two
// active records only when their workspace, type, and content are byte-for-byte
// identical. It never mutates either input. Similarity, paraphrase, or shared words
// are not sufficient grounds for a merge; semantic merge belongs behind a separate
// reviewed consolidation policy.
func MergeExactDuplicates(left, right DerivedMemory, mergedID string, at time.Time) (DerivedMemory, error) {
	if err := left.Validate(); err != nil {
		return DerivedMemory{}, fmt.Errorf("left memory: %w", err)
	}
	if err := right.Validate(); err != nil {
		return DerivedMemory{}, fmt.Errorf("right memory: %w", err)
	}
	if left.Status != DerivedMemoryActive || right.Status != DerivedMemoryActive ||
		left.ID == right.ID || strings.TrimSpace(mergedID) == "" ||
		mergedID == left.ID || mergedID == right.ID ||
		left.WorkspaceID != right.WorkspaceID || left.Kind != right.Kind || left.Content != right.Content {
		return DerivedMemory{}, errIncompatibleMemory
	}
	if at.IsZero() || at.Before(left.UpdatedAt) || at.Before(right.UpdatedAt) {
		return DerivedMemory{}, fmt.Errorf("%w: consolidation time must not precede either input", errIncompatibleMemory)
	}
	sources, err := mergeMemorySources(left.Sources, right.Sources)
	if err != nil {
		return DerivedMemory{}, err
	}
	parents := []string{left.ID, right.ID}
	sort.Strings(parents)
	revision := left.Revision
	if right.Revision > revision {
		revision = right.Revision
	}
	return DerivedMemory{
		ID: mergedID, WorkspaceID: left.WorkspaceID, Kind: left.Kind, Content: left.Content,
		Sources: sources, SupersedesIDs: parents, Revision: revision + 1,
		Status: DerivedMemoryActive, CreatedAt: at, UpdatedAt: at,
	}, nil
}

func mergeMemorySources(left, right []MemorySourceRef) ([]MemorySourceRef, error) {
	byKey := make(map[memorySourceIdentity]MemorySourceRef, len(left)+len(right))
	for _, source := range append(append([]MemorySourceRef(nil), left...), right...) {
		key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
		if existing, ok := byKey[key]; ok {
			if !existing.ObservedAt.IsZero() && !source.ObservedAt.IsZero() && !existing.ObservedAt.Equal(source.ObservedAt) {
				return nil, fmt.Errorf("%w: source %q has conflicting immutable timestamps", errIncompatibleMemory, memorySourceKey(source))
			}
			if existing.ObservedAt.IsZero() && !source.ObservedAt.IsZero() {
				existing.ObservedAt = source.ObservedAt
				byKey[key] = existing
			}
			continue
		}
		byKey[key] = source
	}
	merged := make([]MemorySourceRef, 0, len(byKey))
	for _, source := range byKey {
		merged = append(merged, source)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Kind != merged[j].Kind {
			return merged[i].Kind < merged[j].Kind
		}
		if merged[i].WorkspaceID != merged[j].WorkspaceID {
			return merged[i].WorkspaceID < merged[j].WorkspaceID
		}
		return merged[i].ID < merged[j].ID
	})
	return merged, nil
}

type memorySourceIdentity struct {
	kind        MemorySourceKind
	workspaceID string
	id          string
}

func memorySourceKey(source MemorySourceRef) string {
	return string(source.Kind) + ":" + source.WorkspaceID + ":" + source.ID
}

func validMemoryKind(kind MemoryKind) bool {
	switch kind {
	case MemoryKindPreference, MemoryKindGoal, MemoryKindConstraint, MemoryKindDecision,
		MemoryKindProcedure, MemoryKindLesson, MemoryKindFact:
		return true
	default:
		return false
	}
}

func validMemorySourceKind(kind MemorySourceKind) bool {
	return kind == MemorySourceSessionEvent || kind == MemorySourceArtifact
}
