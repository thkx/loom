package modelconfig

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/model/openai"
)

var ErrEnvironmentOverride = errors.New("provider settings are controlled by LOOM_API_* environment variables")

type Manager struct {
	mu          sync.RWMutex
	path        string
	current     Config
	router      *router.Router
	envOverride bool
}

func DefaultPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(root, "loom", "model.json"), nil
}

// StartupConfig keeps existing environment-variable deployments working. A
// saved local profile is used only when LOOM_API_KEY is not set; environment
// variables remain authoritative when supplied.
func StartupConfig(path string) (Config, bool, error) {
	envOverride := strings.TrimSpace(os.Getenv("LOOM_API_KEY")) != "" ||
		strings.TrimSpace(os.Getenv("LOOM_API_BASE")) != "" ||
		strings.TrimSpace(os.Getenv("LOOM_MODEL")) != "" ||
		strings.TrimSpace(os.Getenv("LOOM_PLAN_MODEL")) != "" ||
		strings.TrimSpace(os.Getenv("LOOM_REVIEW_MODEL")) != ""
	if strings.TrimSpace(os.Getenv("LOOM_API_KEY")) != "" {
		c := Config{
			Provider: ProviderOpenAICompatible,
			BaseURL:  strings.TrimSpace(os.Getenv("LOOM_API_BASE")),
			APIKey:   strings.TrimSpace(strings.Split(os.Getenv("LOOM_API_KEY"), ",")[0]),
			Model:    strings.TrimSpace(os.Getenv("LOOM_MODEL")),
		}
		if c.BaseURL == "" {
			c.BaseURL = DefaultBaseURL
		}
		if c.Model == "" {
			c.Model = DefaultModel
		}
		return c, envOverride, nil
	}
	c, err := Load(path)
	if err != nil {
		return Config{}, false, err
	}
	if base := strings.TrimSpace(os.Getenv("LOOM_API_BASE")); base != "" {
		c.BaseURL = base
	}
	if model := strings.TrimSpace(os.Getenv("LOOM_MODEL")); model != "" {
		c.Model = model
	}
	if c.APIKey != "" {
		if err := c.Validate(); err != nil {
			return Config{}, false, err
		}
	}
	return c, envOverride, nil
}

func NewManager(path string, r *router.Router, initial Config, envOverride bool) *Manager {
	return &Manager{path: path, current: initial, router: r, envOverride: envOverride}
}

func (m *Manager) Public() PublicConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p := m.current.Public()
	if m.envOverride {
		p.Source = "environment"
	} else {
		p.Source = "local"
	}
	return p
}

func (m *Manager) Update(next Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.envOverride {
		return ErrEnvironmentOverride
	}
	if strings.TrimSpace(next.APIKey) == "" {
		next.APIKey = m.current.APIKey
	}
	next.APIKey = strings.TrimSpace(next.APIKey)
	if err := next.Validate(); err != nil {
		return err
	}
	if err := Save(m.path, next); err != nil {
		return err
	}
	if err := apply(m.router, next); err != nil {
		if m.current.APIKey == "" {
			_ = os.Remove(m.path)
		} else {
			_ = Save(m.path, m.current)
		}
		return fmt.Errorf("apply provider settings: %w", err)
	}
	m.current = next
	return nil
}

func (m *Manager) TestConnection(ctx context.Context, candidate Config) error {
	m.mu.RLock()
	if strings.TrimSpace(candidate.APIKey) == "" {
		candidate.APIKey = m.current.APIKey
	}
	candidate.APIKey = strings.TrimSpace(candidate.APIKey)
	if m.router == nil || m.router.TokenBudgetStore == nil || strings.TrimSpace(m.router.TokenBudgetAccount) == "" {
		m.mu.RUnlock()
		return errors.New("provider connection failed; check the Base URL, API key, model ID, and provider availability")
	}
	tokenBudgetStore := m.router.TokenBudgetStore
	tokenBudgetAccount := m.router.TokenBudgetAccount
	m.mu.RUnlock()
	if err := candidate.Validate(); err != nil {
		return err
	}

	// A connection test is still a billable Provider request. Run it through
	// an isolated Router so it uses the candidate settings without replacing
	// the live routes, while sharing the durable account-wide token budget.
	probe := router.New()
	probe.TokenBudgetStore = tokenBudgetStore
	probe.TokenBudgetAccount = tokenBudgetAccount
	if err := apply(probe, candidate); err != nil {
		return errors.New("provider connection failed; check the Base URL, API key, model ID, and provider availability")
	}
	_, err := probe.Do(ctx, api.Request{
		Route:     "default",
		Messages:  []api.Message{{Role: "user", Content: "Reply with OK."}},
		MaxTokens: 8,
	})
	if err != nil {
		return errors.New("provider connection failed; check the Base URL, API key, model ID, and provider availability")
	}
	return nil
}

func apply(r *router.Router, c Config) error {
	if r == nil {
		return errors.New("model router is unavailable")
	}
	provider := openai.New(c.BaseURL)
	inputPrice, outputPrice, priceKnown := c.UnitPrices()
	prices := map[string]router.Price{}
	if priceKnown {
		prices["default"] = router.Price{In: inputPrice, Out: outputPrice}
		prices["plan"] = router.Price{In: inputPrice, Out: outputPrice}
		prices["review"] = router.Price{In: inputPrice, Out: outputPrice}
	}
	key := keypool.KeyEntry{ID: "local", Value: c.APIKey}
	return r.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"default": provider.Chat},
		Keys:      map[string][]keypool.KeyEntry{"default": {key}},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "default", Name: c.Model},
			"plan":    {Provider: "default", Name: c.Model},
			"review":  {Provider: "default", Name: c.Model},
		},
		Prices: prices,
		Routes: map[string][]string{
			"default": {"default"},
			"plan":    {"plan"},
			"review":  {"review"},
		},
	})
}

func IsConfigured(c Config) bool {
	return strings.TrimSpace(c.APIKey) != ""
}
