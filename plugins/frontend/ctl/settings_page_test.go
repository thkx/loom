package ctl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/modelconfig"
)

func TestSettingsPageNeverRendersAPIKey(t *testing.T) {
	manager := modelconfig.NewManager(filepath.Join(t.TempDir(), "model.json"), router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: modelconfig.DefaultBaseURL, APIKey: "private-secret", Model: "model-a"}, false)
	s := &SubmissionServer{Settings: manager}
	w := httptest.NewRecorder()
	s.handleSettingsPage(w, httptest.NewRequest(http.MethodGet, "/ui/settings", nil))
	if w.Code != http.StatusOK { t.Fatalf("status = %d", w.Code) }
	body := w.Body.String()
	if strings.Contains(body, "private-secret") { t.Fatal("settings page leaked API key") }
	if !strings.Contains(body, "Leave blank to keep the current key") || !strings.Contains(body, "model-a") {
		t.Fatalf("settings page missing configured state: %s", body)
	}
}

func TestSettingsUpdatePersistsAndAppliesWithoutEchoingKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	manager := modelconfig.NewManager(path, router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: modelconfig.DefaultBaseURL, APIKey: "preserve-secret", Model: "old-model"}, false)
	s := &SubmissionServer{Settings: manager}
	form := url.Values{
		"provider": {"openai-compatible"},
		"base_url": {modelconfig.DefaultBaseURL},
		"api_key": {""},
		"model": {"new-model"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSettingsUpdate(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/ui/settings?saved=1" {
		t.Fatalf("response = %d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	stored, err := modelconfig.Load(path)
	if err != nil { t.Fatal(err) }
	if stored.Model != "new-model" || stored.APIKey != "preserve-secret" {
		t.Fatalf("stored settings = %#v", stored)
	}
	if strings.Contains(w.Body.String(), "preserve-secret") { t.Fatal("save response leaked API key") }
}

func TestSettingsEnvironmentOverrideCannotBeChangedInUI(t *testing.T) {
	manager := modelconfig.NewManager(filepath.Join(t.TempDir(), "model.json"), router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: modelconfig.DefaultBaseURL, APIKey: "env-secret", Model: "env-model"}, true)
	s := &SubmissionServer{Settings: manager}
	form := url.Values{"provider": {"openai-compatible"}, "base_url": {modelconfig.DefaultBaseURL}, "model": {"new-model"}}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSettingsUpdate(w, req)
	if w.Code != http.StatusConflict { t.Fatalf("status = %d, want 409", w.Code) }
}

func TestSettingsConnectionTestUsesCandidateWithoutReturningProviderBody(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	manager := modelconfig.NewManager(filepath.Join(t.TempDir(), "model.json"), router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "current-secret", Model: "test-model"}, false)
	s := &SubmissionServer{Settings: manager}
	form := url.Values{"provider": {"openai-compatible"}, "base_url": {server.URL}, "api_key": {"candidate-secret"}, "model": {"candidate-model"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSettingsTest(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/ui/settings?tested=1" {
		t.Fatalf("response = %d location=%q", w.Code, w.Header().Get("Location"))
	}
	if auth != "Bearer candidate-secret" { t.Fatalf("authorization header = %q", auth) }
	body, _ := json.Marshal(manager.Public())
	if strings.Contains(string(body), "candidate-secret") { t.Fatal("public config leaked candidate key") }
}
