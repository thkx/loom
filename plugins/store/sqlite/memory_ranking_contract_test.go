package sqlite

import (
	"math"
	"testing"
	"time"
)

// temporalDecayFactor is a test-only reference contract for P7 memory ranking.
// It is deliberately not wired into production retrieval until P7-A approves
// the metadata and ranking API. The caller supplies the clock for determinism.
func temporalDecayFactor(now, observedAt time.Time, halfLife time.Duration) (float64, error) {
	if halfLife <= 0 {
		return 0, errInvalidMemoryDecayHalfLife
	}
	if observedAt.IsZero() {
		// Legacy evidence without a timestamp must retain neutral treatment.
		return 1, nil
	}
	age := now.Sub(observedAt)
	if age < 0 {
		// Clock skew / future-dated evidence must not receive a bonus.
		age = 0
	}
	return math.Exp2(-float64(age) / float64(halfLife)), nil
}

var errInvalidMemoryDecayHalfLife = memoryDecayContractError("half-life must be positive")

type memoryDecayContractError string

func (e memoryDecayContractError) Error() string { return string(e) }

func TestMemoryTemporalDecayContractUsesInjectedClockAndHalfLife(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	halfLife := 30 * 24 * time.Hour
	tests := []struct {
		name      string
		observed  time.Time
		want      float64
	}{
		{name: "missing timestamp is neutral", want: 1},
		{name: "now is full relevance", observed: now, want: 1},
		{name: "future timestamp is clamped", observed: now.Add(24 * time.Hour), want: 1},
		{name: "one half life", observed: now.Add(-halfLife), want: 0.5},
		{name: "two half lives", observed: now.Add(-2 * halfLife), want: 0.25},
		{name: "three half lives", observed: now.Add(-3 * halfLife), want: 0.125},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := temporalDecayFactor(now, tt.observed, halfLife)
			if err != nil {
				t.Fatalf("temporalDecayFactor: %v", err)
			}
			if math.Abs(got-tt.want) > 1e-12 {
				t.Fatalf("decay=%0.12f, want %0.12f", got, tt.want)
			}
		})
	}
}

func TestMemoryTemporalDecayContractRejectsInvalidHalfLife(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, halfLife := range []time.Duration{0, -time.Second} {
		if _, err := temporalDecayFactor(now, now, halfLife); err == nil {
			t.Fatalf("half-life %s must be rejected", halfLife)
		}
	}
}

func TestMemoryTemporalDecayContractDoesNotMutateSourceTimestamp(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	observedAt := now.Add(-90 * 24 * time.Hour)
	before := observedAt
	if _, err := temporalDecayFactor(now, observedAt, 30*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if !observedAt.Equal(before) {
		t.Fatalf("ranking changed source timestamp: got %s, want %s", observedAt, before)
	}
}

func TestMemoryTemporalDecayContractIsDeterministicForFixedClock(t *testing.T) {
	now := time.Unix(1_800_000_000, 123_000_000).UTC()
	observedAt := now.Add(-45*24*time.Hour - 7*time.Second)
	first, err := temporalDecayFactor(now, observedAt, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 20; attempt++ {
		got, err := temporalDecayFactor(now, observedAt, 30*24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if got != first {
			t.Fatalf("attempt %d changed result: got %.17g, want %.17g", attempt, got, first)
		}
	}
}
