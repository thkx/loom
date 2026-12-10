package sqlite

import (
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
