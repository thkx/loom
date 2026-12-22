package modelconfig

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveLoadAndPublicConfigNeverExposeAPIKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "model.json")
	want := Config{
		Provider: ProviderOpenAICompatible,
		BaseURL:  "https://api.example.test/v1",
		APIKey:   "secret-test-value",
		Model:    "model-test",
	}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("loaded config = %#v, want %#v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode = %o, want 600", info.Mode().Perm())
	}
	public := got.Public()
	if !public.Configured || public.Model != want.Model || public.BaseURL != want.BaseURL {
		t.Fatalf("public settings = %#v", public)
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(strings.Join([]string{
		public.Provider, public.BaseURL, public.Model,
	}, " "))), strings.ToLower(want.APIKey)) {
		t.Fatal("public settings contain API key")
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != ProviderOpenAICompatible || got.BaseURL != DefaultBaseURL ||
		got.Model != DefaultModel || got.APIKey != "" {
		t.Fatalf("defaults = %#v", got)
	}
}

func TestSaveRejectsInvalidSettings(t *testing.T) {
	valid := Config{Provider: ProviderOpenAICompatible, BaseURL: DefaultBaseURL, APIKey: "key", Model: "model"}
	tests := []struct {
		name string
		edit func(*Config)
	}{
		{"unsupported provider", func(c *Config) { c.Provider = "unknown" }},
		{"non-http URL", func(c *Config) { c.BaseURL = "file:///tmp/key" }},
		{"URL credentials", func(c *Config) { c.BaseURL = "https://user:pass@example.test/v1" }},
		{"URL query", func(c *Config) { c.BaseURL = "https://example.test/v1?key=secret" }},
		{"empty model", func(c *Config) { c.Model = " " }},
		{"empty key", func(c *Config) { c.APIKey = " " }},
		{"multiline key", func(c *Config) { c.APIKey = "key\nvalue" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := valid
			tt.edit(&c)
			if err := Save(filepath.Join(t.TempDir(), "settings.json"), c); err == nil {
				t.Fatal("Save accepted invalid settings")
			}
		})
	}
}

func TestLoadRejectsUnknownFieldsAndTrailingJSON(t *testing.T) {
	for name, body := range map[string]string{
		"unknown field":  `{"provider":"openai-compatible","base_url":"https://api.openai.com/v1","api_key":"key","model":"m","extra":true}`,
		"trailing value": `{"provider":"openai-compatible","base_url":"https://api.openai.com/v1","api_key":"key","model":"m"} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatal("Load accepted invalid JSON")
			}
		})
	}
}

func TestUnitPricesDistinguishesLegacyDefaultCustomAndExplicitFree(t *testing.T) {
	legacyDefault := Defaults()
	if in, out, known := legacyDefault.UnitPrices(); !known || in != 0.15 || out != 0.6 {
		t.Fatalf("legacy default prices = %v/%v known=%t", in, out, known)
	}
	legacyCustom := legacyDefault
	legacyCustom.Model = "vendor/custom-model"
	if in, out, known := legacyCustom.UnitPrices(); known || in != 0 || out != 0 {
		t.Fatalf("legacy custom prices = %v/%v known=%t, want unknown", in, out, known)
	}
	legacyCustomEndpoint := legacyDefault
	legacyCustomEndpoint.BaseURL = "https://gateway.example.test/v1"
	if in, out, known := legacyCustomEndpoint.UnitPrices(); known || in != 0 || out != 0 {
		t.Fatalf("legacy custom endpoint prices = %v/%v known=%t, want unknown", in, out, known)
	}
	free := legacyCustom
	free.PriceConfigured = true
	if in, out, known := free.UnitPrices(); !known || in != 0 || out != 0 {
		t.Fatalf("explicit free prices = %v/%v known=%t", in, out, known)
	}
}

func TestLoadLegacyCustomModelDoesNotInheritDefaultPrice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.json")
	body := `{"provider":"openai-compatible","base_url":"https://api.openai.com/v1","api_key":"key","model":"vendor/custom-model"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, known := got.UnitPrices(); known {
		t.Fatal("legacy custom model inherited default model pricing")
	}
}

func TestExplicitUnknownPriceOverridesLegacyDefaultFallback(t *testing.T) {
	c := Defaults()
	c.PriceSet = true
	if _, _, known := c.UnitPrices(); known {
		t.Fatal("explicitly blank price fields fell back to the legacy default rate")
	}
	if c.Public().PriceConfigured {
		t.Fatal("public config reported explicitly unknown pricing as configured")
	}
}
