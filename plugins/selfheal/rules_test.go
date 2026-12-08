package selfheal

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
)

func toolEvent(sessionID, name, result, action string, t time.Time) api.SessionEvent {
	// The helper models an approved call by default. Tests for execution errors
	// and pre-execution denials must use toolEventWithOutcome explicitly.
	executed := action == "allow" || action == "confirm"
	approved := executed
	return toolEventWithOutcome(sessionID, name, result, action, executed, approved, t)
}

func toolEventWithOutcome(sessionID, name, result, action string, executed, approved bool, t time.Time) api.SessionEvent {
	p, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Result   string `json:"result"`
		Executed bool   `json:"executed"`
		Action   string `json:"action"`
		Approved bool   `json:"approved"`
	}{ID: "tc-" + name, Name: name, Result: result, Executed: executed, Action: action, Approved: approved})
	return api.SessionEvent{ID: fmt.Sprintf("%s-%d", name, t.UnixNano()), SessionID: sessionID, Kind: api.EventToolCall, Time: t, Payload: p}
}

func modelEvent(sessionID string, prompt, completion int, t time.Time) api.SessionEvent {
	p, _ := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{Usage: api.Usage{Prompt: prompt, Completion: completion}}})
	return api.SessionEvent{ID: fmt.Sprintf("model-%d", t.UnixNano()), SessionID: sessionID, Kind: api.EventModelCall, Time: t, Payload: p}
}

func TestConsecutiveToolFailureTriggersAtThreshold(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(2*time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig == nil {
		t0.Fatal("expected signal, got nil")
	}
	if sig.Kind != api.AnomalyConsecutiveToolFailure {
		t0.Errorf("unexpected kind: %v", sig.Kind)
	}
	if sig.Evidence["tool"] != "write_file" || sig.Evidence["streak"] != 3 {
		t0.Errorf("unexpected evidence: %+v", sig.Evidence)
	}
}

func TestConsecutiveToolFailureDoesNotTriggerBelowThreshold(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal, got %+v", sig)
	}
}

func TestConsecutiveToolFailureResetsOnSuccess(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(time.Second)),
		toolEvent("job-1", "write_file", "ok", "allow", base.Add(2*time.Second)), // success resets streak
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(3*time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal after reset, got %+v", sig)
	}
}

func TestConsecutiveToolFailureDifferentToolsDoNotAccumulate(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "run_command", "denied", "confirm", false, false, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(2*time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal when failures alternate tools, got %+v", sig)
	}
}

func TestConsecutiveToolFailureCountsExecutionErrorAsFailure(t0 *testing.T) {
	// 工具实际执行但返回错误：Executed=true、Approved=false，即使 action 仍是 allow。
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "run_command", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "run_command", "error: failed", "allow", true, false, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "run_command", "error: failed", "allow", true, false, base.Add(2*time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig == nil {
		t0.Fatal("expected signal for executed tool errors, got nil")
	}
}

func TestConsecutiveToolFailureIgnoresCallsRejectedBeforeExecution(t *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "denied", "deny", false, false, base),
		toolEventWithOutcome("job-1", "write_file", "user rejected", "confirm", false, false, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "write_file", "denied", "deny", false, false, base.Add(2*time.Second)),
	}
	sig, err := (ConsecutiveToolFailure{Threshold: 2}).Check(events)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t.Fatalf("pre-execution rejections must not count as tool failures: %+v", sig)
	}

	// A rejected call breaks the consecutive execution-failure streak.
	streak := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "write_file", "denied", "deny", false, false, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(2*time.Second)),
	}
	sig, err = (ConsecutiveToolFailure{Threshold: 2}).Check(streak)
	if err != nil {
		t.Fatalf("unexpected error checking interrupted failure streak: %v", err)
	}
	if sig != nil {
		t.Fatalf("a pre-execution rejection must interrupt the failure streak: %+v", sig)
	}
}

func TestConsecutiveToolFailureTreatsApprovedEmptyResultAsSuccess(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "", "confirm", true, true, base),
		toolEventWithOutcome("job-1", "write_file", "", "confirm", true, true, base.Add(time.Second)),
		toolEventWithOutcome("job-1", "write_file", "", "allow", true, true, base.Add(2*time.Second)),
	}
	r := ConsecutiveToolFailure{Threshold: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Fatalf("successful empty results and approved confirm calls must not trigger: %+v", sig)
	}
}

func TestConsecutiveToolFailureSupportsLegacyEventsWithoutOutcomeFields(t0 *testing.T) {
	base := time.Now()
	legacyEvent := func(result, action string, at time.Time) api.SessionEvent {
		payload := json.RawMessage(`{"id":"legacy","name":"run_command","result":"` + result + `","action":"` + action + `"}`)
		return api.SessionEvent{SessionID: "job-1", Kind: api.EventToolCall, Time: at, Payload: payload}
	}

	r := ConsecutiveToolFailure{Threshold: 2}
	successes := []api.SessionEvent{
		legacyEvent("ok", "confirm", base),
		legacyEvent("", "allow", base.Add(time.Second)),
	}
	sig, err := r.Check(successes)
	if err != nil {
		t0.Fatalf("unexpected error for legacy success events: %v", err)
	}
	if sig != nil {
		t0.Fatalf("legacy successful calls must not trigger: %+v", sig)
	}

	failures := []api.SessionEvent{
		legacyEvent("error: failed", "allow", base),
		legacyEvent("error: failed", "allow", base.Add(time.Second)),
	}
	sig, err = r.Check(failures)
	if err != nil {
		t0.Fatalf("unexpected error for legacy failure events: %v", err)
	}
	if sig == nil {
		t0.Fatal("expected explicit legacy error results to trigger")
	}

	denials := []api.SessionEvent{
		legacyEvent("denied", "deny", base),
		legacyEvent("user rejected", "confirm", base.Add(time.Second)),
	}
	sig, err = r.Check(denials)
	if err != nil {
		t0.Fatalf("unexpected error for legacy denial events: %v", err)
	}
	if sig != nil {
		t0.Fatalf("legacy permission/approval denials must not count as execution failures: %+v", sig)
	}
}

func TestConsecutiveToolFailureDefaultThreshold(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base),
		toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(time.Second)),
	}
	r := ConsecutiveToolFailure{} // Threshold left zero -> defaults to 3
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal with only 2 failures against default threshold 3, got %+v", sig)
	}
	events = append(events, toolEventWithOutcome("job-1", "write_file", "error: failed", "allow", true, false, base.Add(2*time.Second)))
	sig, err = r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig == nil {
		t0.Error("expected signal once default threshold of 3 is reached")
	}
}

func TestConsecutiveToolFailurePropagatesUnmarshalError(t0 *testing.T) {
	events := []api.SessionEvent{
		{SessionID: "job-1", Kind: api.EventToolCall, Payload: json.RawMessage(`not json`)},
	}
	r := ConsecutiveToolFailure{}
	_, err := r.Check(events)
	if err == nil {
		t0.Error("expected unmarshal error, got nil")
	}
}

func TestTokenSpikeTriggersOnOutlier(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 100, 50, base),
		modelEvent("job-1", 100, 50, base.Add(time.Second)),
		modelEvent("job-1", 100, 50, base.Add(2*time.Second)),
		modelEvent("job-1", 5000, 5000, base.Add(3*time.Second)), // way above average of 150
	}
	r := TokenSpike{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig == nil {
		t0.Fatal("expected signal, got nil")
	}
	if sig.Kind != api.AnomalyTokenSpike {
		t0.Errorf("unexpected kind: %v", sig.Kind)
	}
}

func TestTokenSpikeDoesNotTriggerWithinNormalRange(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 100, 50, base),
		modelEvent("job-1", 110, 55, base.Add(time.Second)),
		modelEvent("job-1", 95, 45, base.Add(2*time.Second)),
		modelEvent("job-1", 120, 60, base.Add(3*time.Second)),
	}
	r := TokenSpike{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal for normal variance, got %+v", sig)
	}
}

func TestTokenSpikeRequiresMinSamplesBeforeComparing(t0 *testing.T) {
	base := time.Now()
	// Only 2 prior samples when MinSamples=3: even a huge jump on the 2nd call must not trigger.
	events := []api.SessionEvent{
		modelEvent("job-1", 100, 50, base),
		modelEvent("job-1", 100000, 100000, base.Add(time.Second)),
	}
	r := TokenSpike{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal before MinSamples reached, got %+v", sig)
	}
}

func TestTokenSpikeIgnoresMissingUsageSamples(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 0, 0, base),
		modelEvent("job-1", 0, 0, base.Add(time.Second)),
		modelEvent("job-1", 0, 0, base.Add(2*time.Second)),
		modelEvent("job-1", 10000, 10000, base.Add(3*time.Second)),
	}
	sig, err := (TokenSpike{Multiplier: 3, MinSamples: 3}).Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Fatalf("missing usage must not count as baseline samples: %+v", sig)
	}
}

func TestTokenSpikeDoesNotRepeatHistoricalOutlierWhenLatestIsNormal(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 100, 50, base),
		modelEvent("job-1", 100, 50, base.Add(time.Second)),
		modelEvent("job-1", 100, 50, base.Add(2*time.Second)),
		modelEvent("job-1", 5000, 5000, base.Add(3*time.Second)),
		modelEvent("job-1", 110, 50, base.Add(4*time.Second)),
	}
	sig, err := (TokenSpike{Multiplier: 3, MinSamples: 3}).Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Fatalf("historical outlier must not be re-reported after a normal latest call: %+v", sig)
	}
}

func TestTokenSpikePropagatesUnmarshalError(t0 *testing.T) {
	events := []api.SessionEvent{
		{SessionID: "job-1", Kind: api.EventModelCall, Payload: json.RawMessage(`not json`)},
	}
	r := TokenSpike{}
	_, err := r.Check(events)
	if err == nil {
		t0.Error("expected unmarshal error, got nil")
	}
}

func TestSlowStepTriggersOnOutlier(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base),
		modelEvent("job-1", 10, 10, base.Add(1*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(3*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(3*time.Second+60*time.Second)), // 60s gap vs ~1s average
	}
	r := SlowStep{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig == nil {
		t0.Fatal("expected signal, got nil")
	}
	if sig.Kind != api.AnomalySlowStep {
		t0.Errorf("unexpected kind: %v", sig.Kind)
	}
}

func TestSlowStepDoesNotTriggerWithinNormalRange(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base),
		modelEvent("job-1", 10, 10, base.Add(1*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(3*time.Second)),
	}
	r := SlowStep{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal for steady cadence, got %+v", sig)
	}
}

func TestSlowStepDoesNotReuseHistoricalOutlierWhenLatestTimestampRegresses(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base),
		modelEvent("job-1", 10, 10, base.Add(time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(3*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(63*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(62*time.Second)),
	}
	sig, err := (SlowStep{Multiplier: 3, MinSamples: 3}).Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Fatalf("invalid latest timestamp must not re-report an earlier outlier: %+v", sig)
	}
}

func TestSlowStepDoesNotRepeatHistoricalOutlierWhenLatestIsNormal(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base),
		toolEvent("job-1", "read_file", "ok", "allow", base.Add(time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
		toolEvent("job-1", "read_file", "ok", "allow", base.Add(3*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(4*time.Second)),
		toolEvent("job-1", "read_file", "ok", "allow", base.Add(5*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(6*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(66*time.Second)),
		toolEvent("job-1", "read_file", "ok", "allow", base.Add(67*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(68*time.Second)),
	}
	sig, err := (SlowStep{Multiplier: 3, MinSamples: 3}).Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Fatalf("historical slow call must not be re-reported after a normal latest call: %+v", sig)
	}
}

func TestSlowStepIgnoresNegativeDuration(t0 *testing.T) {
	// Out-of-order timestamps shouldn't poison the average or crash.
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base.Add(5*time.Second)),
		modelEvent("job-1", 10, 10, base), // earlier timestamp than previous event
		modelEvent("job-1", 10, 10, base.Add(1*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
	}
	r := SlowStep{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal, got %+v", sig)
	}
}

func TestSlowStepIgnoresNonModelCallEventsForTiming(t0 *testing.T) {
	base := time.Now()
	events := []api.SessionEvent{
		modelEvent("job-1", 10, 10, base),
		toolEvent("job-1", "read_file", "ok", "allow", base.Add(500*time.Millisecond)),
		modelEvent("job-1", 10, 10, base.Add(1*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(2*time.Second)),
		modelEvent("job-1", 10, 10, base.Add(3*time.Second)),
	}
	r := SlowStep{Multiplier: 3.0, MinSamples: 3}
	sig, err := r.Check(events)
	if err != nil {
		t0.Fatalf("unexpected error: %v", err)
	}
	if sig != nil {
		t0.Errorf("expected no signal, got %+v", sig)
	}
}

func TestEmptyEventsProduceNoSignalForAnyRule(t0 *testing.T) {
	rules := []Rule{ConsecutiveToolFailure{}, TokenSpike{}, SlowStep{}}
	for _, r := range rules {
		sig, err := r.Check(nil)
		if err != nil {
			t0.Errorf("%T: unexpected error on empty input: %v", r, err)
		}
		if sig != nil {
			t0.Errorf("%T: expected no signal on empty input, got %+v", r, sig)
		}
	}
}
