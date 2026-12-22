package ctl

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/modelconfig"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestSettingsPageNeverRendersAPIKey(t *testing.T) {
	manager := modelconfig.NewManager(filepath.Join(t.TempDir(), "model.json"), router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: modelconfig.DefaultBaseURL, APIKey: "private-secret", Model: "model-a"}, false)
	s := &SubmissionServer{Settings: manager}
	w := httptest.NewRecorder()
	s.handleSettingsPage(w, httptest.NewRequest(http.MethodGet, "/ui/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "private-secret") {
		t.Fatal("settings page leaked API key")
	}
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
		"api_key":  {""},
		"model":    {"new-model"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSettingsUpdate(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/ui/settings?saved=1" {
		t.Fatalf("response = %d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	stored, err := modelconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Model != "new-model" || stored.APIKey != "preserve-secret" {
		t.Fatalf("stored settings = %#v", stored)
	}
	if _, _, known := stored.UnitPrices(); known {
		t.Fatal("blank price fields should persist unknown pricing")
	}
	if strings.Contains(w.Body.String(), "preserve-secret") {
		t.Fatal("save response leaked API key")
	}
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
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", w.Code)
	}
}

func TestSettingsConnectionTestUsesCandidateWithoutReturningProviderBody(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	budgetStore, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer budgetStore.Close()
	const budgetAccount = "provider:default"
	if err := budgetStore.EnsureTokenBudget(context.Background(), budgetAccount, 1000); err != nil {
		t.Fatal(err)
	}
	probeRouter := router.New()
	probeRouter.TokenBudgetStore = budgetStore
	probeRouter.TokenBudgetAccount = budgetAccount
	manager := modelconfig.NewManager(filepath.Join(t.TempDir(), "model.json"), probeRouter,
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: server.URL, APIKey: "current-secret", Model: "test-model"}, false)
	s := &SubmissionServer{Settings: manager}
	form := url.Values{"provider": {"openai-compatible"}, "base_url": {server.URL}, "api_key": {"candidate-secret"}, "model": {"candidate-model"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSettingsTest(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("response = %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), server.URL) || !strings.Contains(w.Body.String(), "candidate-model") {
		t.Fatalf("connection test did not preserve candidate fields: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "candidate-secret") {
		t.Fatal("connection test response leaked candidate API key")
	}
	if auth != "Bearer candidate-secret" {
		t.Fatalf("authorization header = %q", auth)
	}
	body, _ := json.Marshal(manager.Public())
	if strings.Contains(string(body), "candidate-secret") {
		t.Fatal("public config leaked candidate key")
	}
}

func TestSettingsRoutesRemainBehindLoopbackAndSameOriginGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	manager := modelconfig.NewManager(path, router.New(),
		modelconfig.Config{Provider: modelconfig.ProviderOpenAICompatible, BaseURL: modelconfig.DefaultBaseURL, APIKey: "existing-key", Model: "old-model"}, false)
	s := &SubmissionServer{Settings: manager}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	defer func() {
		_ = listener.Close()
		<-done
	}()
	baseURL := "http://" + listener.Addr().String()
	client := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := client.Get(baseURL + "/ui/settings")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings GET status = %d", resp.StatusCode)
	}

	form := url.Values{"provider": {"openai-compatible"}, "base_url": {modelconfig.DefaultBaseURL}, "model": {"new-model"}}
	post := func(origin string) *http.Request {
		req, err := http.NewRequest(http.MethodPost, baseURL+"/settings", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		return req
	}
	crossSite := post("http://attacker.example")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = client.Do(crossSite)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site settings POST status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cross-site request wrote settings file: %v", err)
	}

	resp, err = client.Do(post(baseURL))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("same-origin settings POST status = %d", resp.StatusCode)
	}
	stored, err := modelconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Model != "new-model" || stored.APIKey != "existing-key" {
		t.Fatalf("saved settings = %#v", stored)
	}
}

func TestSettingsFormDistinguishesBlankAndExplicitZeroPrices(t *testing.T) {
	parse := func(input, output string) modelconfig.Config {
		form := url.Values{
			"provider": {"openai-compatible"}, "base_url": {modelconfig.DefaultBaseURL},
			"api_key": {"key"}, "model": {"custom-model"},
			"input_price_per_million": {input}, "output_price_per_million": {output},
		}
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		got, err := parseSettingsForm(httptest.NewRecorder(), req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	unknown := parse("", "")
	if _, _, known := unknown.UnitPrices(); known {
		t.Fatal("blank price fields should mean unknown")
	}
	free := parse("0", "0")
	if in, out, known := free.UnitPrices(); !known || in != 0 || out != 0 {
		t.Fatalf("explicit zero prices = %v/%v known=%t", in, out, known)
	}
	if _, _, err := parseOptionalPrice("NaN"); err == nil {
		t.Fatal("NaN price should be rejected by the form parser")
	}
}
