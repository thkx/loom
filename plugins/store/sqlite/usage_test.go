package sqlite

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
)

func TestRecordUsagePersistsOneConsistentTimestampAndEstimateFlag(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer store.DB.Close()

	if err := store.RecordUsage("job-1", "coder", "default", "model-a", 12, 7, 0.25, true, true); err != nil {
		t.Fatalf("RecordUsage failed: %v", err)
	}

	var ts int64
	var day, job, agent, route, model string
	var in, out int
	var cost float64
	var costKnown, estimated int
	err = store.DB.QueryRow(`SELECT ts, day, job, agent, route, model, tok_in, tok_out, cost, cost_known, estimated
		FROM usage ORDER BY id DESC LIMIT 1`).Scan(&ts, &day, &job, &agent, &route, &model, &in, &out, &cost, &costKnown, &estimated)
	if err != nil {
		t.Fatalf("read usage row: %v", err)
	}
	if got := time.Unix(ts, 0).In(time.Local).Format("2006-01-02"); got != day {
		t.Fatalf("timestamp/day mismatch: ts day=%q, stored day=%q", got, day)
	}
	if job != "job-1" || agent != "coder" || route != "default" || model != "model-a" {
		t.Fatalf("unexpected usage attribution: job=%q agent=%q route=%q model=%q", job, agent, route, model)
	}
	if in != 12 || out != 7 || cost != 0.25 || costKnown != 1 || estimated != 1 {
		t.Fatalf("unexpected usage values: in=%d out=%d cost=%f cost_known=%d estimated=%d", in, out, cost, costKnown, estimated)
	}
}

func TestRecordUsageReturnsDatabaseErrors(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-error.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := store.DB.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	if err := store.RecordUsage("job-1", "coder", "default", "model-a", 1, 1, 0.01, false, false); err == nil {
		t.Fatal("expected RecordUsage to report the closed database error")
	}
}

func TestJobUsageCostSumsOnlyTheRequestedJob(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-totals.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer store.DB.Close()

	for _, row := range []struct {
		job  string
		cost float64
	}{
		{job: "parent", cost: 0.10},
		{job: "child-a", cost: 0.25},
		{job: "child-a", cost: 0.15},
		{job: "child-b", cost: 0.40},
	} {
		if err := store.RecordUsage(row.job, "agent", "default", "model", 1, 1, row.cost, true, false); err != nil {
			t.Fatalf("RecordUsage(%s) failed: %v", row.job, err)
		}
	}

	got, err := store.JobUsageCost("child-a")
	if err != nil {
		t.Fatalf("JobUsageCost failed: %v", err)
	}
	if got < 0.399999 || got > 0.400001 {
		t.Fatalf("expected child-a usage total 0.40, got %.8f", got)
	}
}

func TestJobUsageCostRejectsUnknownPricing(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-unknown.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.RecordUsage("job-unknown", "agent", "default", "custom-model", 10, 5, 0, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.JobUsageCost("job-unknown"); err == nil || !strings.Contains(err.Error(), "unknown model pricing") {
		t.Fatalf("JobUsageCost error = %v, want unknown pricing", err)
	}
}

func TestLegacyUsageRowsMigrateAsUnknownPricing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-usage.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE usage (
		id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, day TEXT NOT NULL,
		job TEXT, agent TEXT, route TEXT, model TEXT, tok_in INTEGER, tok_out INTEGER,
		cost REAL, estimated INTEGER
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO usage(ts,day,job,cost,estimated) VALUES(1,'1970-01-01','legacy-job',0.12,0)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	var known int
	if err := store.DB.QueryRow("SELECT cost_known FROM usage WHERE job='legacy-job'").Scan(&known); err != nil {
		t.Fatal(err)
	}
	if known != 0 {
		t.Fatalf("legacy cost_known = %d, want unknown (0)", known)
	}
	if _, err := store.JobUsageCost("legacy-job"); err == nil {
		t.Fatal("legacy usage with unknown historical pricing was treated as a known total")
	}
}

func TestJobUsageCostForCompletionReturnsKnownSubtotalWithoutHidingUnknownRows(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-completion.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, row := range []struct {
		model string
		cost  float64
		known bool
	}{
		{model: "priced-model", cost: 0.25, known: true},
		{model: "unpriced-model", cost: 0, known: false},
	} {
		if err := store.RecordUsage("job-1", "agent", "default", row.model, 10, 5, row.cost, row.known, false); err != nil {
			t.Fatal(err)
		}
	}

	knownCost, complete, err := store.JobUsageCostForCompletion("job-1")
	if err != nil {
		t.Fatal(err)
	}
	if knownCost < 0.249999 || knownCost > 0.250001 || complete {
		t.Fatalf("known subtotal=%f complete=%v, want 0.25 and false", knownCost, complete)
	}
	if _, err := store.JobUsageCost("job-1"); err == nil {
		t.Fatal("strict JobUsageCost must continue rejecting unknown pricing")
	}
	var rows, unknown int
	if err := store.DB.QueryRow("SELECT COUNT(*), SUM(CASE WHEN cost_known=0 THEN 1 ELSE 0 END) FROM usage WHERE job='job-1'").Scan(&rows, &unknown); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || unknown != 1 {
		t.Fatalf("usage ledger rows=%d unknown=%d, want 2 and 1", rows, unknown)
	}
}

func TestReconcileJobUsageFromEventsIsIdempotentAndPreservesUnknownPricing(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-reconcile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.DB.SetMaxOpenConns(1) // catch nested-query connection-pool deadlocks
	if err := store.JobStart("job-reconcile", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("job-reconcile", "coder"); err != nil {
		t.Fatal(err)
	}
	response := api.Response{Model: "unpriced-model", Accounting: &api.UsageAccounting{
		CallID: "provider-call-1", Route: "default", Model: "unpriced-model",
		InputTokens: 17, OutputTokens: 9, CostUSD: 0, CostKnown: false, Estimated: true,
	}}
	payload, err := json.Marshal(struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
		Accepted bool         `json:"accepted"`
	}{Request: api.Request{Route: "default"}, Response: response, Accepted: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{ID: "event-1", SessionID: "job-reconcile", Seq: 0,
		Kind: string(api.EventModelCall), Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := store.ReconcileJobUsageFromEvents("job-reconcile"); err != nil {
			t.Fatalf("reconcile pass %d: %v", i+1, err)
		}
	}
	var count int
	var callID, model string
	var input, output, costKnown, estimated int
	if err := store.DB.QueryRow(`SELECT COUNT(*), MAX(call_id), MAX(model), MAX(tok_in), MAX(tok_out), MAX(cost_known), MAX(estimated)
		FROM usage WHERE job='job-reconcile'`).Scan(&count, &callID, &model, &input, &output, &costKnown, &estimated); err != nil {
		t.Fatal(err)
	}
	if count != 1 || callID != "provider-call-1" || model != "unpriced-model" || input != 17 || output != 9 || costKnown != 0 || estimated != 1 {
		t.Fatalf("recovered usage mismatch: count=%d call_id=%q model=%q input=%d output=%d cost_known=%d estimated=%d", count, callID, model, input, output, costKnown, estimated)
	}
	if _, complete, err := store.JobUsageCostForCompletion("job-reconcile"); err != nil || complete {
		t.Fatalf("unknown pricing was not preserved: complete=%v err=%v", complete, err)
	}
}

func TestReconcileJobUsageFromDAGStepEventsPreservesStepAgent(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-dag-reconcile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.DB.SetMaxOpenConns(1) // catch nested-query connection-pool deadlocks
	if err := store.JobStart("job-dag", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("job-dag", "planner"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job-dag", "implement", "coder", "implement task", "done", "ok", "", nil); err != nil {
		t.Fatal(err)
	}
	response := api.Response{Model: "step-model", Accounting: &api.UsageAccounting{
		CallID: "provider-step-call", Route: "default", Model: "step-model",
		InputTokens: 23, OutputTokens: 11, CostUSD: 0.03, CostKnown: true,
	}}
	payload, err := json.Marshal(struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
		Accepted bool         `json:"accepted"`
	}{Request: api.Request{Route: "default"}, Response: response, Accepted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{ID: "event-dag-step", SessionID: "job-dag:implement:generation:2", Seq: 0,
		Kind: string(api.EventModelCall), Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}
	retiredResponse := response
	retiredResponse.Accounting = &api.UsageAccounting{
		CallID: "provider-retired-step-call", Route: "default", Model: "step-model",
		InputTokens: 7, OutputTokens: 3, CostUSD: 0.01, CostKnown: true,
	}
	retiredPayload, err := json.Marshal(struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
		Accepted bool         `json:"accepted"`
	}{Request: api.Request{Route: "default"}, Response: retiredResponse, Accepted: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{ID: "event-retired-step", SessionID: "job-dag:retired:generation:3", Seq: 0,
		Kind: string(api.EventModelCall), Payload: string(retiredPayload)}); err != nil {
		t.Fatal(err)
	}
	if count, err := store.ReconcileJobUsageFromEvents("job-dag"); err != nil || count != 2 {
		t.Fatalf("reconcile count=%d err=%v, want two recovered calls", count, err)
	}
	var agent string
	var inputTokens int
	if err := store.DB.QueryRow("SELECT agent,tok_in FROM usage WHERE call_id='provider-step-call'").Scan(&agent, &inputTokens); err != nil {
		t.Fatal(err)
	}
	if agent != "coder" || inputTokens != 23 {
		t.Fatalf("recovered DAG usage agent=%q input=%d, want coder/23", agent, inputTokens)
	}
	var retiredAgent string
	if err := store.DB.QueryRow("SELECT agent FROM usage WHERE call_id='provider-retired-step-call'").Scan(&retiredAgent); err != nil {
		t.Fatal(err)
	}
	if retiredAgent != "unknown" {
		t.Fatalf("superseded step usage Agent=%q, want explicit unknown attribution", retiredAgent)
	}
}

func TestRecordUsageWithCallIDIsIdempotent(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage-call-id.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i := 0; i < 2; i++ {
		if err := store.RecordUsageWithCallID("same-call", "job-1", "coder", "default", "model-a", 5, 2, 0.01, true, false); err != nil {
			t.Fatalf("record pass %d: %v", i+1, err)
		}
	}
	var count int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM usage WHERE call_id='same-call'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rows for one call ID = %d, want 1", count)
	}
}
