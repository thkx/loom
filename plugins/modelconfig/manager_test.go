package modelconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestManagerUpdateAppliesRuntimeAndKeepsSecretPrivate(t *testing.T) {
	var receivedModel, receivedKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		receivedKey = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		var request struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		receivedModel = request.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`))
	}))
	defer server.Close()

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const budgetAccount = "provider:default"
	if err := store.EnsureTokenBudget(context.Background(), budgetAccount, 1000); err != nil {
		t.Fatal(err)
	}
	r := router.New()
	r.TokenBudgetStore = store
	r.TokenBudgetAccount = budgetAccount
	initial := Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "old-secret", Model: "old-model"}
	m := NewManager(filepath.Join(t.TempDir(), "model.json"), r, initial, false)
	next := Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "new-secret", Model: "new-model", PriceConfigured: true, InputPricePerMillion: 2.5, OutputPricePerMillion: 7.5}
	if err := m.Update(next); err != nil {
		t.Fatal(err)
	}
	if err := m.TestConnection(context.Background(), Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, Model: "new-model"}); err != nil {
		t.Fatal(err)
	}
	if got := r.Price("default"); got.In != 2.5 || got.Out != 7.5 {
		t.Fatalf("applied model price = %#v", got)
	}
	if receivedModel != "new-model" || receivedKey != "new-secret" {
		t.Fatalf("provider received model/key = %q/%q", receivedModel, receivedKey)
	}
	public, err := json.Marshal(m.Public())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(public), "new-secret") {
		t.Fatalf("public settings leaked key: %s", public)
	}
	loaded, err := Load(m.path)
	if err != nil || loaded != next {
		t.Fatalf("persisted config = %#v, err=%v", loaded, err)
	}

	// Router replacement is live: a call through the existing Router pointer
	// immediately uses the updated provider/model without rebuilding the App.
	_, err = r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	if receivedModel != "new-model" {
		t.Fatalf("live route sent model = %q, want new-model", receivedModel)
	}
}

func TestManagerUpdatePreservesBlankAPIKeyAndRejectsEnvironmentOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	initial := Config{Provider: ProviderOpenAICompatible, BaseURL: DefaultBaseURL, APIKey: "keep-this-key", Model: "old"}
	m := NewManager(path, router.New(), initial, false)
	if err := m.Update(Config{Provider: ProviderOpenAICompatible, BaseURL: DefaultBaseURL, Model: "new"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "keep-this-key" || got.Model != "new" {
		t.Fatalf("updated config = %#v", got)
	}

	locked := NewManager(path, router.New(), initial, true)
	if err := locked.Update(initial); err != ErrEnvironmentOverride {
		t.Fatalf("override error = %v", err)
	}
	if locked.Public().Source != "environment" {
		t.Fatalf("source = %q", locked.Public().Source)
	}
}

func TestStartupConfigLoadsLocalSettingsAndHonorsEnvironmentPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	local := Config{Provider: ProviderOpenAICompatible, BaseURL: "https://local.example/v1", APIKey: "local-key", Model: "local-model"}
	if err := Save(path, local); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LOOM_API_KEY", "LOOM_API_BASE", "LOOM_MODEL", "LOOM_PLAN_MODEL", "LOOM_REVIEW_MODEL"} {
		t.Setenv(name, "")
	}
	got, overridden, err := StartupConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if overridden || got != local {
		t.Fatalf("local startup config = %#v, overridden=%t", got, overridden)
	}

	t.Setenv("LOOM_API_BASE", "https://environment.example/v1")
	t.Setenv("LOOM_MODEL", "environment-model")
	got, overridden, err = StartupConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !overridden || got.APIKey != "local-key" || got.BaseURL != "https://environment.example/v1" || got.Model != "environment-model" {
		t.Fatalf("environment overrides = %#v, overridden=%t", got, overridden)
	}

	t.Setenv("LOOM_API_KEY", "environment-key,secondary-key")
	got, overridden, err = StartupConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !overridden || got.APIKey != "environment-key" || got.BaseURL != "https://environment.example/v1" || got.Model != "environment-model" {
		t.Fatalf("environment credentials = %#v, overridden=%t", got, overridden)
	}
}

func TestManagerTestConnectionDoesNotExposeProviderErrorDetails(t *testing.T) {
	const secret = "test-provider-secret"
	var providerCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls++
		http.Error(w, "authentication failed for "+secret, http.StatusUnauthorized)
	}))
	defer server.Close()

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const account = "provider:default"
	if err := store.EnsureTokenBudget(context.Background(), account, 1000); err != nil {
		t.Fatal(err)
	}
	live := router.New()
	live.TokenBudgetStore = store
	live.TokenBudgetAccount = account
	manager := NewManager(filepath.Join(t.TempDir(), "model.json"), live, Config{}, false)
	err := manager.TestConnection(context.Background(), Config{
		Provider: ProviderOpenAICompatible,
		BaseURL:  server.URL,
		APIKey:   secret,
		Model:    "test-model",
	})
	if err == nil {
		t.Fatal("TestConnection unexpectedly succeeded")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("provider error leaked sensitive response details: %v", err)
	}
	if err.Error() != "provider connection failed; check the Base URL, API key, model ID, and provider availability" {
		t.Fatalf("unexpected safe error: %v", err)
	}
	if providerCalls != 1 {
		t.Fatalf("provider calls = %d, want 1 to exercise provider-error sanitization", providerCalls)
	}
}

func TestManagerTestConnectionUsesDurableBudgetAndKeepsLiveRouter(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const account = "provider:default"
	if err := store.EnsureTokenBudget(context.Background(), account, 1000); err != nil {
		t.Fatal(err)
	}

	var receivedModel string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		receivedModel = request.Model
		if request.MaxTokens != 8 {
			t.Errorf("test connection max_tokens = %d, want 8", request.MaxTokens)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":4}}`))
	}))
	defer server.Close()

	live := router.New()
	live.TokenBudgetStore = store
	live.TokenBudgetAccount = account
	var liveCalls int
	if err := live.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"live": func(context.Context, string, string, api.Request) (*api.Response, error) {
			liveCalls++
			return &api.Response{Content: "live route", Usage: api.Usage{Prompt: 1, Completion: 1, TokenUsageAvailable: true}}, nil
		}},
		Keys:   map[string][]keypool.KeyEntry{"live": {{ID: "live-key", Value: "live-key"}}},
		Models: map[string]router.ModelSpec{"live": {Provider: "live", Name: "live-model"}},
		Routes: map[string][]string{"default": {"live"}},
	}); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(filepath.Join(t.TempDir(), "model.json"), live, Config{}, false)
	if err := manager.TestConnection(context.Background(), Config{
		Provider: ProviderOpenAICompatible,
		BaseURL:  server.URL,
		APIKey:   "probe-key",
		Model:    "candidate-model",
	}); err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if receivedModel != "candidate-model" {
		t.Fatalf("probe model = %q, want candidate-model", receivedModel)
	}
	snapshot, err := store.TokenBudget(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Spent != 15 || snapshot.Unknown != 0 || snapshot.Remaining() != 985 {
		t.Fatalf("connection test was not durably settled: %+v remaining=%d", snapshot, snapshot.Remaining())
	}

	resp, err := live.Do(context.Background(), api.Request{Route: "default"})
	if err != nil {
		t.Fatalf("live router changed or became unusable: %v", err)
	}
	if resp.Content != "live route" || liveCalls != 1 {
		t.Fatalf("live router was replaced by probe config: response=%+v calls=%d", resp, liveCalls)
	}
}

func TestManagerTestConnectionFailsClosedWithoutDurableBudget(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer server.Close()

	manager := NewManager(filepath.Join(t.TempDir(), "model.json"), router.New(), Config{}, false)
	err := manager.TestConnection(context.Background(), Config{
		Provider: ProviderOpenAICompatible,
		BaseURL:  server.URL,
		APIKey:   "probe-key",
		Model:    "candidate-model",
	})
	if err == nil {
		t.Fatal("TestConnection unexpectedly succeeded without durable budget configuration")
	}
	if calls != 0 {
		t.Fatalf("provider was called %d times without durable budget configuration", calls)
	}
}

func TestManagerTestConnectionFailsClosedWithoutRouter(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer server.Close()

	manager := NewManager(filepath.Join(t.TempDir(), "model.json"), nil, Config{}, false)
	err := manager.TestConnection(context.Background(), Config{
		Provider: ProviderOpenAICompatible,
		BaseURL:  server.URL,
		APIKey:   "probe-key",
		Model:    "candidate-model",
	})
	if err == nil {
		t.Fatal("TestConnection unexpectedly succeeded without a budget-capable router")
	}
	if calls != 0 {
		t.Fatalf("provider was called %d times without access to the durable budget", calls)
	}
}
