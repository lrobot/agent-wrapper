// Package modelconfig persists a per-instance model selection next to the
// launcher binary as <prefix>.<instance>.toml.
//
// The TypeScript launcher wrote YAML. This build reads TOML and migrates an
// existing <prefix>.<instance>.yaml on first use, so an upgrade does not force a
// re-selection.
package modelconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/lrobot/cld/internal/paths"
)

// ModelConfig is one instance's chosen models plus detected context windows.
type ModelConfig struct {
	Path    string
	Catalog []string
	Models  map[string]string
	Context map[string]int64
}

// LoadModelConfig reads a TOML selection file, migrating a sibling YAML file
// when no TOML exists yet.
func LoadModelConfig(path string) (*ModelConfig, error) {
	cfg := &ModelConfig{Path: path, Models: map[string]string{}, Context: map[string]int64{}}

	if !paths.FileExists(path) {
		yamlPath := strings.TrimSuffix(path, ".toml") + ".yaml"
		if paths.FileExists(yamlPath) {
			if err := migrateYAMLConfig(yamlPath, path, cfg); err != nil {
				return nil, err
			}
			return cfg, nil
		}
		return cfg, nil
	}

	var raw struct {
		Catalog []string          `toml:"catalog"`
		Models  map[string]string `toml:"models"`
		Context map[string]int64  `toml:"context"`
	}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.Catalog = raw.Catalog
	for k, v := range raw.Models {
		cfg.Models[k] = v
	}
	for k, v := range raw.Context {
		cfg.Context[k] = v
	}
	return cfg, nil
}

// Get returns a model slot, or "" when unset.
func (c *ModelConfig) Get(name string) string { return c.Models[name] }

// Primary returns ANTHROPIC_MODEL.
func (c *ModelConfig) Primary() string { return c.Models["ANTHROPIC_MODEL"] }

// Context returns a detected context window, or 0 when unknown.
func (c *ModelConfig) Window(modelID string) int64 { return c.Context[modelID] }

// Save writes the TOML file.
func (c *ModelConfig) Save() error {
	type out struct {
		Catalog []string          `toml:"catalog,omitempty"`
		Models  map[string]string `toml:"models,omitempty"`
		Context map[string]int64  `toml:"context,omitempty"`
	}
	payload := out{Models: c.Models, Catalog: c.Catalog}
	if len(c.Context) > 0 {
		payload.Context = c.Context
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(c.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := toml.NewEncoder(f)
	return enc.Encode(payload)
}

// migrateYAMLConfig converts the flat two-section YAML the TS build wrote. The
// shape is small and fixed, so a targeted line parser is enough and avoids a
// YAML dependency for a one-way migration.
func migrateYAMLConfig(yamlPath, tomlPath string, cfg *ModelConfig) error {
	data, err := os.ReadFile(yamlPath)
	if err != nil {
		return err
	}
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && strings.HasSuffix(trimmed, ":") {
			section = strings.TrimSuffix(trimmed, ":")
			continue
		}
		idx := strings.Index(trimmed, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:idx])
		value := strings.TrimSpace(trimmed[idx+1:])
		value = strings.Trim(value, `"'`)
		switch section {
		case "models":
			if value != "" {
				cfg.Models[key] = value
			}
		case "context":
			var n int64
			if _, err := fmt.Sscanf(value, "%d", &n); err == nil && n > 0 {
				cfg.Context[key] = n
			}
		}
	}
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("migrate %s: %w", yamlPath, err)
	}
	// Keep the original for reference; deleting user files silently is worse
	// than leaving a stale one that is no longer read.
	fmt.Printf("migrated %s -> %s (the .yaml file is no longer read)\n", yamlPath, tomlPath)
	return nil
}

// CodexCatalog also accepts the old single-model selection without rewriting it.
func (c *ModelConfig) CodexCatalog() []string {
	if c.Catalog == nil && c.Get("model") != "" {
		return []string{c.Get("model")}
	}
	return c.Catalog
}
