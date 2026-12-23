package sqlite

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
