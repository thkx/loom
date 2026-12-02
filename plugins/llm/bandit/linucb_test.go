package bandit

import (
	"context"
	"encoding/json"
	"testing"
)

func TestLinUCBOrderWithoutFeaturesFallsBackToFixedOrder(t *testing.T) {
	l := NewLinUCB(nil)
	cands := []string{"a", "b", "c"}
	// No WithFeatures applied to ctx: should return cands unchanged (no Fallback configured).
	got := l.Order(context.Background(), "default", cands)
	if len(got) != len(cands) {
		t.Fatalf("expected %d candidates, got %d", len(cands), len(got))
	}
}

func TestLinUCBLearnsToPreferConsistentlyRewardedArm(t *testing.T) {
	l := NewLinUCB(nil)
	l.MinTrials = 1 // disable forced cold-start exploration bonus for a clean signal
	x := Features{1, 0.5, 0, 0.1, 0, 0.5, 0, 0, 0}
	ctx := WithFeatures(context.Background(), x)

	// Feed many rounds of feedback: "good" always gets reward 1, "bad" always gets reward 0.
	for i := 0; i < 50; i++ {
		l.Feedback(ctx, "default", "good", 1.0, 0, 1.0)
		l.Feedback(ctx, "default", "bad", 0.0, 0, 1.0)
	}

	// After learning, repeatedly ordering should pick "good" first the vast majority of the time.
	goodFirst := 0
	trials := 50
	for i := 0; i < trials; i++ {
		order := l.Order(ctx, "default", []string{"good", "bad"})
		if len(order) > 0 && order[0] == "good" {
			goodFirst++
		}
	}
	if goodFirst < trials/2 {
		t.Errorf("expected LinUCB to prefer the consistently rewarded arm most of the time, "+
			"got good-first %d/%d", goodFirst, trials)
	}
}

func TestLinUCBOrderProbsReturnsNormalizedDistribution(t *testing.T) {
	l := NewLinUCB(nil)
	x := Features{1, 0.5, 0, 0.1, 0, 0.5, 0, 0, 0}
	ctx := WithFeatures(context.Background(), x)
	_, probs, chosen := l.OrderProbs(ctx, "default", []string{"a", "b"})
	if chosen == "" {
		t.Fatal("expected a chosen model")
	}
	sum := 0.0
	for _, p := range probs {
		sum += p
	}
	if sum < 0.999 || sum > 1.001 {
		t.Errorf("expected probabilities to sum to ~1, got %v (sum=%v)", probs, sum)
	}
}

func TestLinUCBSaveAndLoadRoundTrip(t *testing.T) {
	l := NewLinUCB(nil)
	x := Features{1, 0.5, 0, 0.1, 0, 0.5, 0, 0, 0}
	ctx := WithFeatures(context.Background(), x)
	l.Feedback(ctx, "default", "model-a", 0.9, 0.01, 1.0)

	store := newMemStateStore()
	if err := l.SaveTo(store); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}

	l2 := NewLinUCB(nil)
	if err := l2.LoadFrom(store); err != nil {
		t.Fatalf("LoadFrom failed: %v", err)
	}
	if l2.Arms["default"]["model-a"].N != 1 {
		t.Errorf("expected loaded arm to have N=1, got %+v", l2.Arms["default"]["model-a"])
	}
}

func TestLinUCBLoadFromIncompatibleVersionKeepsEmptyState(t *testing.T) {
	store := newMemStateStore()
	store.SaveState("linucb", FeatVersion+1, map[string]any{}) // wrong version

	l := NewLinUCB(nil)
	if err := l.LoadFrom(store); err != nil {
		t.Fatalf("LoadFrom should not error on version mismatch: %v", err)
	}
	if len(l.Arms) != 0 {
		t.Errorf("expected empty Arms after version-mismatched load, got %v", l.Arms)
	}
}

// memStateStore is a minimal in-memory bandit.StateStore for tests, avoiding a dependency
// on the sqlite package (which would pull in a real file-backed database for a unit test).
type memStateStore struct {
	name    string
	version int
	data    []byte
}

func newMemStateStore() *memStateStore { return &memStateStore{} }

func (s *memStateStore) SaveState(name string, version int, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.name, s.version, s.data = name, version, b
	return nil
}

func (s *memStateStore) LoadState(name string, version int, v any) (bool, error) {
	if s.name != name || s.version != version || s.data == nil {
		return false, nil
	}
	return true, json.Unmarshal(s.data, v)
}
