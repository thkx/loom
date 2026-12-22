package sqlite

import (
	"path/filepath"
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
	var estimated int
	err = store.DB.QueryRow(`SELECT ts, day, job, agent, route, model, tok_in, tok_out, cost, estimated
		FROM usage ORDER BY id DESC LIMIT 1`).Scan(&ts, &day, &job, &agent, &route, &model, &in, &out, &cost, &estimated)
	if err != nil {
		t.Fatalf("read usage row: %v", err)
	}
	if got := time.Unix(ts, 0).In(time.Local).Format("2006-01-02"); got != day {
		t.Fatalf("timestamp/day mismatch: ts day=%q, stored day=%q", got, day)
	}
	if job != "job-1" || agent != "coder" || route != "default" || model != "model-a" {
		t.Fatalf("unexpected usage attribution: job=%q agent=%q route=%q model=%q", job, agent, route, model)
	}
	if in != 12 || out != 7 || cost != 0.25 || estimated != 1 {
		t.Fatalf("unexpected usage values: in=%d out=%d cost=%f estimated=%d", in, out, cost, estimated)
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
