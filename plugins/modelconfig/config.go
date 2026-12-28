// Package modelconfig stores the local OpenAI-compatible provider settings used by
// the personal Workspace UI. The API key is intentionally never part of the
// public settings representation.
package modelconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	ProviderOpenAICompatible = "openai-compatible"
	DefaultBaseURL           = "https://api.openai.com/v1"
	DefaultModel             = "gpt-4o-mini"
)

type Config struct {
	Provider              string  `json:"provider"`
	BaseURL               string  `json:"base_url"`
	APIKey                string  `json:"api_key"`
	Model                 string  `json:"model"`
	PriceSet              bool    `json:"price_set,omitempty"`
	PriceConfigured       bool    `json:"price_configured,omitempty"`
	InputPricePerMillion  float64 `json:"input_price_per_million,omitempty"`
	OutputPricePerMillion float64 `json:"output_price_per_million,omitempty"`
}

type PublicConfig struct {
	Provider              string  `json:"provider"`
	BaseURL               string  `json:"base_url"`
	Model                 string  `json:"model"`
	Configured            bool    `json:"configured"`
	Source                string  `json:"source"`
	PriceConfigured       bool    `json:"price_configured"`
	InputPricePerMillion  float64 `json:"input_price_per_million"`
	OutputPricePerMillion float64 `json:"output_price_per_million"`
}

func Defaults() Config {
	return Config{Provider: ProviderOpenAICompatible, BaseURL: DefaultBaseURL, Model: DefaultModel}
}

func (c Config) Public() PublicConfig {
	input, output, known := c.UnitPrices()
	return PublicConfig{
		Provider:              c.Provider,
		BaseURL:               c.BaseURL,
		Model:                 c.Model,
		Configured:            strings.TrimSpace(c.APIKey) != "",
		PriceConfigured:       known,
		InputPricePerMillion:  input,
		OutputPricePerMillion: output,
	}
}

func (c Config) UnitPrices() (input, output float64, known bool) {
	if c.PriceConfigured {
		return c.InputPricePerMillion, c.OutputPricePerMillion, true
	}
	if c.PriceSet {
		return 0, 0, false
	}
	// Preserve the historical default rate only for the historical default
	// endpoint and model. A compatible third-party endpoint may use the same
	// model ID with different pricing.
	if c.BaseURL == DefaultBaseURL && c.Model == DefaultModel {
		return 0.15, 0.6, true
	}
	return 0, 0, false
}

func (c Config) Validate() error {
	if c.Provider != ProviderOpenAICompatible {
		return fmt.Errorf("unsupported provider %q", c.Provider)
	}
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") ||
		parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("Base URL must be an absolute HTTP(S) URL without credentials, query, or fragment")
	}
	if strings.TrimSpace(c.Model) == "" || len(c.Model) > 256 {
		return errors.New("model must contain 1 to 256 characters")
	}
	if math.IsNaN(c.InputPricePerMillion) || math.IsInf(c.InputPricePerMillion, 0) || c.InputPricePerMillion < 0 ||
		math.IsNaN(c.OutputPricePerMillion) || math.IsInf(c.OutputPricePerMillion, 0) || c.OutputPricePerMillion < 0 {
		return errors.New("model prices must be finite non-negative USD per 1M tokens")
	}
	if strings.TrimSpace(c.APIKey) == "" || len(c.APIKey) > 4096 ||
		strings.ContainsAny(c.APIKey, "\r\n\x00") {
		return errors.New("API key must contain 1 to 4096 characters and no line breaks")
	}
	return nil
}

func Load(path string) (Config, error) {
	c := Defaults()
	info, statErr := os.Lstat(path)
	if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return Config{}, errors.New("model settings file must not be a symbolic link")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return Config{}, fmt.Errorf("read model settings: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return Config{}, fmt.Errorf("protect model settings file: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("decode model settings: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return Config{}, errors.New("decode model settings: unexpected trailing data")
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid model settings: %w", err)
	}
	return c, nil
}

func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode model settings: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("protect settings directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".loom-model-settings-*")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("protect temporary settings file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write settings file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close settings file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace settings file: %w", err)
	}
	return nil
}
