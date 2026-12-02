package bandit

import (
	"testing"
	"time"
)

func validLog() DecisionLog {
	return DecisionLog{
		ID: "d1", Time: time.Now(), Route: "default",
		X:        Features{1, 0.5, 0, 0.1, 0, 0.5, 0, 0, 0},
		Cands:    []string{"a", "b"},
		Probs:    map[string]float64{"a": 0.6, "b": 0.4},
		Action:   "a",
		Executed: "a",
		Quality:  0.8, Cost: 0.01, Reward: 0.75,
	}
}

func TestValidateLogsAcceptsCleanRecord(t *testing.T) {
	ok, dropped := ValidateLogs([]DecisionLog{validLog()})
	if len(ok) != 1 || dropped != 0 {
		t.Fatalf("expected 1 valid record and 0 dropped, got valid=%d dropped=%d", len(ok), dropped)
	}
}

func TestValidateLogsDropsMismatchedExecutedAction(t *testing.T) {
	d := validLog()
	d.Executed = "b" // first candidate failed, fell back to b: inconsistent for attribution
	ok, dropped := ValidateLogs([]DecisionLog{d})
	if len(ok) != 0 || dropped != 1 {
		t.Fatalf("expected record to be dropped for Executed != Action, got valid=%d dropped=%d", len(ok), dropped)
	}
}

func TestValidateLogsDropsActionNotInCands(t *testing.T) {
	d := validLog()
	d.Action, d.Executed = "c", "c" // "c" is not one of Cands
	ok, dropped := ValidateLogs([]DecisionLog{d})
	if len(ok) != 0 || dropped != 1 {
		t.Fatalf("expected record to be dropped for action not in cands, got valid=%d dropped=%d", len(ok), dropped)
	}
}

func TestValidateLogsDropsProbsNotSummingToOne(t *testing.T) {
	d := validLog()
	d.Probs = map[string]float64{"a": 0.6, "b": 0.6} // sums to 1.2
	ok, dropped := ValidateLogs([]DecisionLog{d})
	if len(ok) != 0 || dropped != 1 {
		t.Fatalf("expected record to be dropped for probs not summing to 1, got valid=%d dropped=%d", len(ok), dropped)
	}
}

func TestValidateLogsDropsWrongFeatureDimension(t *testing.T) {
	d := validLog()
	d.X = Features{1, 2, 3} // wrong dimension
	ok, dropped := ValidateLogs([]DecisionLog{d})
	if len(ok) != 0 || dropped != 1 {
		t.Fatalf("expected record to be dropped for wrong feature dimension, got valid=%d dropped=%d", len(ok), dropped)
	}
}

func TestWithLambdaRecomputesReward(t *testing.T) {
	logs := []DecisionLog{{Quality: 1.0, Cost: 0.02}}
	out := WithLambda(logs, 0.5, 0.01)
	want := Reward(1.0, 0.02, 0.5, 0.01)
	if out[0].Reward != want {
		t.Errorf("expected recomputed reward %v, got %v", want, out[0].Reward)
	}
	// Original slice must not be mutated (WithLambda should return a new slice).
	if logs[0].Reward != 0 {
		t.Errorf("expected original logs slice to be untouched, got reward %v", logs[0].Reward)
	}
}
