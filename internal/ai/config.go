package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"qingdb/internal/store"
)

const (
	configFile    = "ai_config.json"
	deepSeekURL   = "https://api.deepseek.com/v1"
	deepSeekModel = "deepseek-flash"
)

// Serialize read-modify-write saves within this process, including across Store instances.
var configSaveMu sync.Mutex

type ProviderPreset struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	BaseURL     string   `json:"baseUrl"`
	Models      []string `json:"models"`
	RequiresKey bool     `json:"requiresKey"`
}

type Config struct {
	Provider    string  `json:"provider"`
	BaseURL     string  `json:"baseUrl"`
	APIKey      string  `json:"apiKey"`
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"maxTokens"`
}

type ConfigDTO struct {
	Provider    string           `json:"provider"`
	BaseURL     string           `json:"baseUrl"`
	APIKey      string           `json:"apiKey"`
	HasAPIKey   bool             `json:"hasApiKey"`
	KeepAPIKey  bool             `json:"keepApiKey"`
	Model       string           `json:"model"`
	Temperature float64          `json:"temperature"`
	MaxTokens   int              `json:"maxTokens"`
	Presets     []ProviderPreset `json:"presets"`
}

type TestResult struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	LatencyMs int64  `json:"latencyMs"`
}

func providerPresets() []ProviderPreset {
	return []ProviderPreset{
		{ID: "deepseek", Name: "DeepSeek", BaseURL: deepSeekURL, Models: []string{deepSeekModel, "deepseek-v4-pro"}, RequiresKey: true},
		{ID: "qwen3", Name: "通义千问 Qwen3", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Models: []string{"qwen-plus", "qwen3-coder-plus", "qwen3-max"}, RequiresKey: true},
		{ID: "ollama", Name: "本地 Ollama", BaseURL: "http://127.0.0.1:11434/v1", Models: []string{"qwen3:8b", "deepseek-r1:8b"}},
		{ID: "custom", Name: "OpenAI Compatible 自定义", Models: []string{}, RequiresKey: true},
	}
}

func LoadConfig(st *store.Store) (Config, error) {
	data, err := os.ReadFile(filepath.Join(st.Dir(), configFile))
	if errors.Is(err, os.ErrNotExist) {
		return Config{Provider: "deepseek", BaseURL: deepSeekURL, Model: deepSeekModel, Temperature: 0.2, MaxTokens: 2048}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("read AI configuration: %w", err)
	}
	cfg.APIKey, err = st.DecryptSecret(cfg.APIKey)
	if err != nil {
		return Config{}, fmt.Errorf("read AI API key: %w", err)
	}
	return cfg, nil
}

func GetConfigDTO(st *store.Store) (ConfigDTO, error) {
	cfg, err := LoadConfig(st)
	if err != nil {
		return ConfigDTO{}, err
	}
	return cfg.dto(), nil
}

func SaveConfig(st *store.Store, dto ConfigDTO) (ConfigDTO, error) {
	configSaveMu.Lock()
	defer configSaveMu.Unlock()

	cfg, err := ResolveConfig(st, dto)
	if err != nil {
		return ConfigDTO{}, err
	}
	saved := cfg.dto()
	cfg.APIKey, err = st.EncryptSecret(cfg.APIKey)
	if err != nil {
		return ConfigDTO{}, err
	}
	if err := st.WritePrivateJSON(configFile, cfg); err != nil {
		return ConfigDTO{}, err
	}
	return saved, nil
}

func ResolveConfig(st *store.Store, dto ConfigDTO) (Config, error) {
	cfg := Config{
		Provider: dto.Provider, BaseURL: dto.BaseURL, APIKey: dto.APIKey,
		Model: dto.Model, Temperature: dto.Temperature, MaxTokens: dto.MaxTokens,
	}
	if dto.KeepAPIKey && cfg.APIKey == "" {
		old, err := LoadConfig(st)
		if err != nil {
			return Config{}, err
		}
		cfg.APIKey = old.APIKey
	}
	return cfg, nil
}

func (cfg Config) dto() ConfigDTO {
	return ConfigDTO{
		Provider: cfg.Provider, BaseURL: cfg.BaseURL, HasAPIKey: cfg.APIKey != "",
		Model: cfg.Model, Temperature: cfg.Temperature, MaxTokens: cfg.MaxTokens,
		Presets: providerPresets(),
	}
}
