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
	"github.com/thkx/loom/plugins/llm/router"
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
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	r := router.New()
	initial := Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "old-secret", Model: "old-model"}
	m := NewManager(filepath.Join(t.TempDir(), "model.json"), r, initial, false)
	next := Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "new-secret", Model: "new-model"}
	if err := m.Update(next); err != nil {
		t.Fatal(err)
	}
	if err := m.TestConnection(context.Background(), Config{Provider: ProviderOpenAICompatible, BaseURL: server.URL, Model: "new-model"}); err != nil {
		t.Fatal(err)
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
	resp, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != "new-model" || receivedModel != "new-model" {
		t.Fatalf("live route model = %q, request=%q", resp.Model, receivedModel)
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
