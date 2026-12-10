package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestRecordUsagePersistsCacheAvailabilityAndProvenance(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	err = store.RecordUsage("job-1", "planner", "default", "model-a",
		api.Usage{Prompt: 100, Completion: 25, CacheHit: 60, CacheMiss: 40, CacheAvailable: true},
		0.0125, false)
	if err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	var job, agent, route, model string
	var in, out, hit, miss, available, estimated int
	var cost float64
	err = store.DB.QueryRow(`SELECT job,agent,route,model,tok_in,tok_out,cache_hit,cache_miss,cache_available,estimated,cost FROM usage ORDER BY id DESC LIMIT 1`).
		Scan(&job, &agent, &route, &model, &in, &out, &hit, &miss, &available, &estimated, &cost)
	if err != nil {
		t.Fatalf("query usage: %v", err)
	}
	if job != "job-1" || agent != "planner" || route != "default" || model != "model-a" {
		t.Fatalf("unexpected usage identity: %s %s %s %s", job, agent, route, model)
	}
	if in != 100 || out != 25 || hit != 60 || miss != 40 || available != 1 || estimated != 0 {
		t.Fatalf("unexpected usage fields: in=%d out=%d hit=%d miss=%d available=%d estimated=%d", in, out, hit, miss, available, estimated)
	}
	if cost != 0.0125 {
		t.Fatalf("unexpected cost: %f", cost)
	}
}

func TestRecordUsageKeepsUnsupportedCacheUnavailable(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	if err := store.RecordUsage("job-2", "worker", "default", "model-b",
		api.Usage{Prompt: 80, Completion: 10}, 0, true); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	var hit, miss, available, estimated int
	if err := store.DB.QueryRow(`SELECT cache_hit,cache_miss,cache_available,estimated FROM usage`).Scan(&hit, &miss, &available, &estimated); err != nil {
		t.Fatalf("query usage: %v", err)
	}
	if hit != 0 || miss != 0 || available != 0 || estimated != 1 {
		t.Fatalf("unsupported cache and estimated usage must be distinguishable: hit=%d miss=%d available=%d estimated=%d", hit, miss, available, estimated)
	}
}

func TestOpenMigratesLegacyUsageCacheColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE usage (
		id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, day TEXT NOT NULL,
		job TEXT, agent TEXT, route TEXT, model TEXT,
		tok_in INTEGER, tok_out INTEGER, cost REAL, estimated INTEGER
	)`)
	if err != nil {
		t.Fatalf("create legacy usage table: %v", err)
	}
	_, err = db.Exec(`INSERT INTO usage(ts,day,job,agent,route,model,tok_in,tok_out,cost,estimated)
		VALUES(1,'2026-01-01','legacy-job','legacy-agent','default','old-model',12,3,0.01,0)`)
	if err != nil {
		t.Fatalf("insert legacy usage: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy database: %v", err)
	}
	defer store.Close()

	var hit, miss, available int
	if err := store.DB.QueryRow(`SELECT cache_hit,cache_miss,cache_available FROM usage WHERE job='legacy-job'`).
		Scan(&hit, &miss, &available); err != nil {
		t.Fatalf("read migrated legacy row: %v", err)
	}
	if hit != 0 || miss != 0 || available != 0 {
		t.Fatalf("legacy cache fields should default to unavailable: hit=%d miss=%d available=%d", hit, miss, available)
	}
	if err := store.RecordUsage("new-job", "worker", "default", "new-model",
		api.Usage{Prompt: 20, Completion: 5, CacheHit: 10, CacheMiss: 10, CacheAvailable: true}, 0.02, false); err != nil {
		t.Fatalf("RecordUsage after migration: %v", err)
	}
}

func TestUsageAggregatesGroupRawCallsWithoutLosingAvailability(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	calls := []struct {
		job, agent, route, model string
		usage                    api.Usage
		cost                     float64
		estimated                bool
	}{
		{"job-1", "planner", "default", "model-a", api.Usage{Prompt: 100, Completion: 20, CacheHit: 60, CacheMiss: 40, CacheAvailable: true}, 0.01, false},
		{"job-1", "planner", "default", "model-a", api.Usage{Prompt: 50, Completion: 10}, 0.005, true},
		{"job-1", "worker", "default", "model-b", api.Usage{Prompt: 30, Completion: 5, CacheHit: 10, CacheMiss: 20, CacheAvailable: true}, 0.003, false},
		{"job-2", "planner", "default", "model-a", api.Usage{Prompt: 7, Completion: 2}, 0.001, false},
	}
	for _, call := range calls {
		if err := store.RecordUsage(call.job, call.agent, call.route, call.model, call.usage, call.cost, call.estimated); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	got, err := store.UsageAggregates("job-1")
	if err != nil {
		t.Fatalf("UsageAggregates: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected two job-1 buckets, got %d: %+v", len(got), got)
	}
	planner := got[0]
	if planner.Agent != "planner" || planner.InputTokens != 150 || planner.OutputTokens != 30 ||
		planner.CacheHitTokens != 60 || planner.CacheMissTokens != 40 ||
		planner.CacheAvailableCount != 1 || planner.CacheUnavailableCount != 1 ||
		planner.EstimatedCount != 1 || planner.CallCount != 2 || planner.Cost < 0.0149 || planner.Cost > 0.0151 {
		t.Fatalf("unexpected planner aggregate: %+v", planner)
	}
	all, err := store.UsageAggregates("")
	if err != nil {
		t.Fatalf("UsageAggregates all jobs: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected three distinct raw-call buckets, got %d: %+v", len(all), all)
	}
}
