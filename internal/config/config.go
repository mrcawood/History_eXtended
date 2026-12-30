// Package config loads hx config from YAML. Env overrides take precedence.
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config holds resolved paths and settings. Paths use XDG defaults when not in file.
type Config struct {
	SpoolDir              string   `yaml:"spool_dir"`
	BlobDir               string   `yaml:"blob_dir"`
	DbPath                string   `yaml:"db_path"`
	RetentionEventsMonths int      `yaml:"retention_events_months"`
	RetentionBlobsDays    int      `yaml:"retention_blobs_days"`
	BlobDiskCapGB         float64  `yaml:"blob_disk_cap_gb"`
	AllowlistMode         bool     `yaml:"allowlist_mode"`
	AllowlistBins         []string `yaml:"allowlist_bins"`
	IgnorePatterns        []string `yaml:"ignore_patterns"`
	// Ollama (M5): semantic search and LLM explanations
	OllamaEnabled    bool         `yaml:"ollama_enabled"`
	OllamaBaseURL    string       `yaml:"ollama_base_url"`
	OllamaEmbedModel string       `yaml:"ollama_embed_model"`
	OllamaChatModel  string       `yaml:"ollama_chat_model"`
	Search           SearchConfig `yaml:"search"`
}

// SearchConfig controls interactive history search (Ctrl-R / hx search).
type SearchConfig struct {
	EnterAccept   bool   `yaml:"enter_accept"`   // true = run on Enter; false = insert for edit (default)
	DefaultFilter string `yaml:"default_filter"` // global, host, dir, session
	DefaultMode   string `yaml:"default_mode"`   // fuzzy, prefix, fts, semantic
	UIStyle       string `yaml:"ui_style"`       // full, inline (Phase 2 TUI)
	InlineHeight  int    `yaml:"inline_height"`
}

type rawConfig struct {
	SpoolDir              string        `yaml:"spool_dir"`
	BlobDir               string        `yaml:"blob_dir"`
	DbPath                string        `yaml:"db_path"`
	RetentionEventsMonths int           `yaml:"retention_events_months"`
	RetentionBlobsDays    int           `yaml:"retention_blobs_days"`
	BlobDiskCapGB         float64       `yaml:"blob_disk_cap_gb"`
	AllowlistMode         bool          `yaml:"allowlist_mode"`
	AllowlistBins         []string      `yaml:"allowlist_bins"`
	IgnorePatterns        []string      `yaml:"ignore_patterns"`
	OllamaEnabled         *bool         `yaml:"ollama_enabled"`
	OllamaBaseURL         string        `yaml:"ollama_base_url"`
	OllamaEmbedModel      string        `yaml:"ollama_embed_model"`
	OllamaChatModel       string        `yaml:"ollama_chat_model"`
	Search                *SearchConfig `yaml:"search"`
}

// Load reads config from XDG_CONFIG_HOME/hx/config.yaml. Missing file uses defaults.
// Env overrides: HX_SPOOL_DIR, HX_BLOB_DIR, HX_DB_PATH.
func Load() (*Config, error) {
	dataHome := xdgDataHome()
	configHome := xdgConfigHome()
	configPath := filepath.Join(configHome, "hx", "config.yaml")

	c := &Config{
		SpoolDir:              defaultSpoolDir(dataHome),
		BlobDir:               filepath.Join(dataHome, "hx", "blobs"),
		DbPath:                filepath.Join(dataHome, "hx", "hx.db"),
		RetentionEventsMonths: 12,
		RetentionBlobsDays:    90,
		BlobDiskCapGB:         2.0,
		OllamaEnabled:         true,
		OllamaBaseURL:         "http://localhost:11434",
		OllamaEmbedModel:      "nomic-embed-text",
		OllamaChatModel:       "llama3.2",
	}

	b, err := os.ReadFile(configPath)
	if err == nil {
		var raw rawConfig
		if err := yaml.Unmarshal(b, &raw); err != nil {
			return nil, err
		}
		applyRawConfig(c, &raw, dataHome)
	}
	applyEnvOverrides(c)
	return c, nil
}

func applyRawConfig(c *Config, raw *rawConfig, dataHome string) {
	if raw.SpoolDir != "" {
		c.SpoolDir = resolvePath(raw.SpoolDir, dataHome)
	}
	if raw.BlobDir != "" {
		c.BlobDir = resolvePath(raw.BlobDir, dataHome)
	}
	if raw.DbPath != "" {
		c.DbPath = resolvePath(raw.DbPath, dataHome)
	}
	if raw.RetentionEventsMonths > 0 {
		c.RetentionEventsMonths = raw.RetentionEventsMonths
	}
	if raw.RetentionBlobsDays > 0 {
		c.RetentionBlobsDays = raw.RetentionBlobsDays
	}
	if raw.BlobDiskCapGB > 0 {
		c.BlobDiskCapGB = raw.BlobDiskCapGB
	}
	c.AllowlistMode = raw.AllowlistMode
	if len(raw.AllowlistBins) > 0 {
		c.AllowlistBins = raw.AllowlistBins
	}
	if len(raw.IgnorePatterns) > 0 {
		c.IgnorePatterns = raw.IgnorePatterns
	}
	if raw.OllamaEnabled != nil {
		c.OllamaEnabled = *raw.OllamaEnabled
	}
	if raw.OllamaBaseURL != "" {
		c.OllamaBaseURL = raw.OllamaBaseURL
	}
	if raw.OllamaEmbedModel != "" {
		c.OllamaEmbedModel = raw.OllamaEmbedModel
	}
	if raw.OllamaChatModel != "" {
		c.OllamaChatModel = raw.OllamaChatModel
	}
	if raw.Search != nil {
		if raw.Search.DefaultFilter != "" {
			c.Search.DefaultFilter = raw.Search.DefaultFilter
		}
		if raw.Search.DefaultMode != "" {
			c.Search.DefaultMode = raw.Search.DefaultMode
		}
		if raw.Search.UIStyle != "" {
			c.Search.UIStyle = raw.Search.UIStyle
		}
		if raw.Search.InlineHeight > 0 {
			c.Search.InlineHeight = raw.Search.InlineHeight
		}
		c.Search.EnterAccept = raw.Search.EnterAccept
	}
}

func applyEnvOverrides(c *Config) {
	if v := os.Getenv("HX_SPOOL_DIR"); v != "" {
		c.SpoolDir = v
	}
	if v := os.Getenv("HX_BLOB_DIR"); v != "" {
		c.BlobDir = v
	}
	if v := os.Getenv("HX_DB_PATH"); v != "" {
		c.DbPath = v
	}
}

func xdgDataHome() string {
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

func xdgConfigHome() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

// defaultSpoolDir prefers a RAM-backed spool in the per-user runtime directory
// (tmpfs on Linux), falling back to the data home when no runtime dir exists.
// Both hxd and hx-emit resolve this the same way so they agree on the path.
func defaultSpoolDir(dataHome string) string {
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if runtime == "" {
		runtime = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	if fi, err := os.Stat(runtime); err == nil && fi.IsDir() {
		return filepath.Join(runtime, "hx", "spool")
	}
	return filepath.Join(dataHome, "hx", "spool")
}

// resolvePath expands $XDG_DATA_HOME, $XDG_RUNTIME_DIR, $HOME in paths from config file.
func resolvePath(p, dataHome string) string {
	return filepath.Clean(os.Expand(p, func(key string) string {
		if key == "XDG_DATA_HOME" {
			return dataHome
		}
		if key == "XDG_CONFIG_HOME" {
			return xdgConfigHome()
		}
		if key == "XDG_RUNTIME_DIR" {
			return os.Getenv("XDG_RUNTIME_DIR")
		}
		if key == "HOME" {
			home, _ := os.UserHomeDir()
			return home
		}
		return ""
	}))
}
