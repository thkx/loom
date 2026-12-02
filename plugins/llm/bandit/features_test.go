package bandit

import (
	"context"
	"math"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestBuildFeaturesDimensionAndBias(t *testing.T) {
	x := BuildFeatures([]api.Message{{Role: "user", Content: "hello"}}, false, 0)
	if len(x) != FeatDim {
		t.Fatalf("expected %d dims, got %d", FeatDim, len(x))
	}
	if x[0] != 1 {
		t.Errorf("expected bias dim to be 1, got %v", x[0])
	}
	if x[1] != 0.5 || x[5] != 0.5 {
		t.Errorf("expected hard/uncertain to default to 0.5 without a classifier, got hard=%v uncertain=%v", x[1], x[5])
	}
}

func TestBuildFeaturesHasToolsDim(t *testing.T) {
	withTools := BuildFeatures([]api.Message{{Content: "x"}}, true, 0)
	withoutTools := BuildFeatures([]api.Message{{Content: "x"}}, false, 0)
	if withTools[2] != 1 {
		t.Errorf("expected tools dim to be 1 when hasTools=true, got %v", withTools[2])
	}
	if withoutTools[2] != 0 {
		t.Errorf("expected tools dim to be 0 when hasTools=false, got %v", withoutTools[2])
	}
}

func TestBuildFeaturesRetryDim(t *testing.T) {
	first := BuildFeatures([]api.Message{{Content: "x"}}, false, 1)
	retry := BuildFeatures([]api.Message{{Content: "x"}}, false, 2)
	if first[4] != 0 {
		t.Errorf("expected retry dim 0 on first round, got %v", first[4])
	}
	if retry[4] != 1 {
		t.Errorf("expected retry dim 1 on round > 1, got %v", retry[4])
	}
}

func TestBuildFeaturesCategoryGuess(t *testing.T) {
	code := BuildFeatures([]api.Message{{Content: "please fix this bug in the function"}}, false, 0)
	if code[6] != 1 {
		t.Errorf("expected code category dim set, got %v", code)
	}
	math_ := BuildFeatures([]api.Message{{Content: "求解这个方程"}}, false, 0)
	if math_[7] != 1 {
		t.Errorf("expected math category dim set, got %v", math_)
	}
	research := BuildFeatures([]api.Message{{Content: "帮我搜索一下资料"}}, false, 0)
	if research[8] != 1 {
		t.Errorf("expected research category dim set, got %v", research)
	}
}

func TestBuildFeaturesFromDecisionUsesRealSignals(t *testing.T) {
	d := Decision{Category: "code", Difficulty: "hard", NeedsTools: true, Confidence: 0.9}
	x := BuildFeaturesFromDecision([]api.Message{{Content: "x"}}, false, 0, d)
	if x[1] != 1 {
		t.Errorf("expected hard dim 1 for hard difficulty, got %v", x[1])
	}
	if x[2] != 1 {
		t.Errorf("expected tools dim 1 from Decision.NeedsTools even without hasTools, got %v", x[2])
	}
	wantUncertain := 1 - 0.9
	if math.Abs(x[5]-wantUncertain) > 1e-9 {
		t.Errorf("expected uncertain dim %v, got %v", wantUncertain, x[5])
	}
	if x[6] != 1 {
		t.Errorf("expected code category dim set from Decision.Category, got %v", x)
	}
}

func TestBuildFeaturesFromDecisionEasyDifficulty(t *testing.T) {
	d := Decision{Difficulty: "easy"}
	x := BuildFeaturesFromDecision([]api.Message{{Content: "x"}}, false, 0, d)
	if x[1] != 0 {
		t.Errorf("expected hard dim 0 for explicit easy difficulty, got %v", x[1])
	}
}

func TestBuildFeaturesFromDecisionUnknownDifficultyIsNeutral(t *testing.T) {
	d := Decision{} // no Difficulty set at all
	x := BuildFeaturesFromDecision([]api.Message{{Content: "x"}}, false, 0, d)
	if x[1] != 0.5 {
		t.Errorf("expected hard dim 0.5 when Difficulty is unset, got %v", x[1])
	}
}

func TestWithFeaturesRoundTrip(t *testing.T) {
	x := Features{1, 2, 3}
	ctx := WithFeatures(context.Background(), x)
	got := FeaturesFrom(ctx)
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Errorf("expected features to round-trip through context, got %v", got)
	}
}

func TestFeaturesFromEmptyContext(t *testing.T) {
	got := FeaturesFrom(context.Background())
	if got != nil {
		t.Errorf("expected nil features from a context with none set, got %v", got)
	}
}

func TestRewardClampedToUnitInterval(t *testing.T) {
	// High cost relative to costRef should pull reward down but never below 0.
	r := Reward(0.1, 10, 1.0, 0.01)
	if r < 0 || r > 1 {
		t.Errorf("expected reward in [0,1], got %v", r)
	}
	if r != 0 {
		t.Errorf("expected reward to be clamped to 0 for very high cost, got %v", r)
	}
	// Zero cost and perfect quality should give reward 1.
	r2 := Reward(1.0, 0, 0.3, 0.01)
	if r2 != 1 {
		t.Errorf("expected reward 1 for perfect quality and zero cost, got %v", r2)
	}
}
