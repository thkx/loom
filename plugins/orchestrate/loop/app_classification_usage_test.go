package loop

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestLogClassificationTracePersistsUsagePricingAvailability(t *testing.T) {
	for _, tc := range []struct {
		name           string
		configurePrice bool
		wantCostKnown  int
	}{
		{name: "unknown price", wantCostKnown: 0},
		{name: "explicit zero price", configurePrice: true, wantCostKnown: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.Open(filepath.Join(t.TempDir(), "classification-usage.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			const jobID = "classification-usage-job"
			if err := store.JobStart(jobID, "classify task", "workspace", t.TempDir()); err != nil {
				t.Fatal(err)
			}
			if err := store.SetJobAgent(jobID, "direct"); err != nil {
				t.Fatal(err)
			}

			prices := map[string]router.Price{}
			if tc.configurePrice {
				prices["classifier-model"] = router.Price{}
			}
			r := router.New()
			if err := r.Apply(router.Config{
				Providers: map[string]router.ChatFunc{
					"fake": func(context.Context, string, string, api.Request) (*api.Response, error) {
						return nil, nil
					},
				},
				Models: map[string]router.ModelSpec{
					"classifier-model": {Provider: "fake", Name: "classifier-model"},
				},
				Prices: prices,
				Routes: map[string][]string{"default": {"classifier-model"}},
			}); err != nil {
				t.Fatal(err)
			}

			app := &App{Store: store, Router: r}
			classification := &intent.ClassificationTrace{
				Request: api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "classify task"}}},
				Response: api.Response{
					Model: "classifier-model",
					Usage: api.Usage{Prompt: 17, Completion: 5, TokenUsageAvailable: true},
				},
			}
			if err := app.logClassificationTrace(context.Background(), jobID, classification); err != nil {
				t.Fatalf("log classification trace: %v", err)
			}

			var agent, route, model string
			var input, output, costKnown, estimated int
			if err := store.DB.QueryRow(`SELECT agent, route, model, tok_in, tok_out, cost_known, estimated FROM usage WHERE job=?`, jobID).
				Scan(&agent, &route, &model, &input, &output, &costKnown, &estimated); err != nil {
				t.Fatalf("read classifier usage: %v", err)
			}
			if agent != "direct" || route != "default" || model != "classifier-model" || input != 17 || output != 5 {
				t.Fatalf("unexpected classifier usage: agent=%q route=%q model=%q input=%d output=%d", agent, route, model, input, output)
			}
			if costKnown != tc.wantCostKnown || estimated != 0 {
				t.Fatalf("classifier pricing flags cost_known=%d estimated=%d, want %d and 0", costKnown, estimated, tc.wantCostKnown)
			}
		})
	}
}
