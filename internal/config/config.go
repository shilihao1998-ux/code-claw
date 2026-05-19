package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultConfigRelativePath = "config/app.json"

type AppConfig struct {
	Agent    AgentConfig    `json:"agent"`
	MiniMax  MiniMaxConfig  `json:"minimax"`
	DeepSeek DeepSeekConfig `json:"deepseek"`
	Codex    CodexConfig    `json:"codex"`
	Maven    MavenConfig    `json:"maven"`
	Java     JavaConfig     `json:"java"`
	Logs     LogsConfig     `json:"logs"`
	Project  ProjectConfig  `json:"project"`
	Repair   RepairConfig   `json:"repair"`
	Workflow WorkflowConfig `json:"workflow"`
}

type AgentConfig struct {
	Provider      string `json:"provider"`
	DefaultPrompt string `json:"defaultPrompt"`
	SystemPrompt  string `json:"systemPrompt"`
}

type MiniMaxConfig struct {
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
}

type DeepSeekConfig struct {
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
}

type CodexConfig struct {
	Path string `json:"path"`
}

type MavenConfig struct {
	Path            string `json:"path"`
	SettingsPath    string `json:"settingsPath"`
	LocalRepository string `json:"localRepository"`
	Offline         bool   `json:"offline"`
}

type JavaConfig struct {
	Home string `json:"home"`
}

type LogsConfig struct {
	Root string `json:"root"`
}

type ProjectConfig struct {
	AllowedRoots []string `json:"allowedRoots"`
}

type RepairConfig struct {
	Enabled       bool   `json:"enabled"`
	Provider      string `json:"provider"`
	CheckProvider string `json:"checkProvider"`
	MaxAttempts   int    `json:"maxAttempts"`
}

type WorkflowConfig struct {
	Implementation ImplementationConfig `json:"implementation"`
}

type ImplementationConfig struct {
	MaxTurns int `json:"maxTurns"`
}

func Load(workDir string) (*AppConfig, error) {
	configPath := filepath.Join(workDir, defaultConfigRelativePath)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败 %s: %w", configPath, err)
	}

	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败 %s: %w", configPath, err)
	}

	cfg.MiniMax.APIKey = strings.TrimSpace(cfg.MiniMax.APIKey)
	cfg.MiniMax.BaseURL = strings.TrimSpace(cfg.MiniMax.BaseURL)
	cfg.MiniMax.Model = strings.TrimSpace(cfg.MiniMax.Model)
	cfg.DeepSeek.APIKey = strings.TrimSpace(cfg.DeepSeek.APIKey)
	cfg.DeepSeek.BaseURL = strings.TrimSpace(cfg.DeepSeek.BaseURL)
	cfg.DeepSeek.Model = strings.TrimSpace(cfg.DeepSeek.Model)
	cfg.Codex.Path = strings.TrimSpace(cfg.Codex.Path)
	cfg.Maven.Path = strings.TrimSpace(cfg.Maven.Path)
	cfg.Maven.SettingsPath = strings.TrimSpace(cfg.Maven.SettingsPath)
	cfg.Maven.LocalRepository = strings.TrimSpace(cfg.Maven.LocalRepository)
	cfg.Java.Home = strings.TrimSpace(cfg.Java.Home)
	cfg.Logs.Root = strings.TrimSpace(cfg.Logs.Root)
	cfg.Agent.Provider = strings.TrimSpace(cfg.Agent.Provider)
	cfg.Agent.DefaultPrompt = strings.TrimSpace(cfg.Agent.DefaultPrompt)
	cfg.Agent.SystemPrompt = strings.TrimSpace(cfg.Agent.SystemPrompt)
	cfg.Repair.Provider = strings.TrimSpace(cfg.Repair.Provider)
	cfg.Repair.CheckProvider = strings.TrimSpace(cfg.Repair.CheckProvider)
	if cfg.Repair.MaxAttempts < 0 {
		cfg.Repair.MaxAttempts = 0
	}
	if cfg.Workflow.Implementation.MaxTurns <= 0 {
		cfg.Workflow.Implementation.MaxTurns = 10
	}
	for i := range cfg.Project.AllowedRoots {
		cfg.Project.AllowedRoots[i] = strings.TrimSpace(cfg.Project.AllowedRoots[i])
	}

	return &cfg, nil
}
