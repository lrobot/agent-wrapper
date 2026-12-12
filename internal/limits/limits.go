// Package limits holds the network and limit-resolution helpers shared by the
// interactive selector in both launchers.
package limits

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/paths"
)

// newJSONRequest builds an authenticated GET. Both auth styles are attempted by
// the caller via the returned request shape, because gateways differ.
func NewJSONRequest(url, apiKey string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	// x-api-key and Bearer together: an OpenAI-compatible gateway ignores the
	// one it does not use, and an Anthropic-shaped one ignores Authorization.
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("accept", "application/json")
	return req, nil
}

// doRequest performs the request with a bounded timeout.
func DoRequest(req *http.Request) ([]byte, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// ModelLimits is the model_limits.toml table: a last-resort source of context
// windows for ids a gateway reports without limits.
type ModelLimits struct {
	Global      limitsEntry            `toml:"global"`
	ByProvider  map[string]limitsEntry `toml:"-"`
	rawProvider map[string]limitsEntry
}

type limitsEntry struct {
	Overrides      map[string]limitsValues `toml:"overrides"`
	Alias          map[string]string       `toml:"alias"`
	DefaultContext *int64                  `toml:"-"`
	DefaultLimits  *limitsValues           `toml:"default_limits"`
}

type limitsValues struct {
	Context *int64 `toml:"context"`
	Output  *int64 `toml:"output"`
}

// LoadModelLimits reads model_limits.toml next to the instance file.
func LoadModelLimits() (*ModelLimits, error) {
	path := modelLimitsPath()
	if path == "" || !paths.FileExists(path) {
		return &ModelLimits{ByProvider: map[string]limitsEntry{}}, nil
	}
	var raw map[string]limitsEntry
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	limits := &ModelLimits{ByProvider: map[string]limitsEntry{}}
	for key, entry := range raw {
		if key == "global" {
			limits.Global = entry
			continue
		}
		limits.ByProvider[key] = entry
	}
	return limits, nil
}

// Resolve returns a context window for an id, preferring an explicit override
// then the provider default. Zero means "still unknown".
func (m *ModelLimits) Resolve(provider, id string) int64 {
	if m == nil {
		return 0
	}
	for _, entry := range []limitsEntry{m.Global, m.ByProvider[provider]} {
		if entry.Overrides != nil {
			if v, ok := entry.Overrides[id]; ok && v.Context != nil && *v.Context > 0 {
				return *v.Context
			}
		}
	}
	if entry, ok := m.ByProvider[provider]; ok && entry.DefaultLimits != nil &&
		entry.DefaultLimits.Context != nil && *entry.DefaultLimits.Context > 0 {
		return *entry.DefaultLimits.Context
	}
	return 0
}

// modelLimitsPath is the limits table beside the instance file, then beside the
// provider types file.
func modelLimitsPath() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_MODEL_LIMITS_CONFIG")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_MODEL_LIMITS_YAML")); v != "" {
		return v
	}
	// Beside the instance file, beside the provider types, then the sibling of
	// the types checkout (agent-tools keeps it there). Any hit is fine: the table
	// is a lookup aid, not authority.
	var candidates []string
	candidates = append(candidates, filepath.Join(paths.BinDir(), "model_limits.toml"))
	if instPath, err := instances.InstancesPath(); err == nil && instPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(instPath), "model_limits.toml"))
	}
	for _, typesPath := range instances.TypesCandidates() {
		dir := filepath.Dir(typesPath)
		candidates = append(candidates,
			filepath.Join(dir, "model_limits.toml"),
			// ai-info cache -> .../agent-tools/pi-exts/pi-yaml-providers
			filepath.Join(filepath.Dir(dir), "foundation", "agent-tools", "pi-exts", "pi-yaml-providers", "model_limits.toml"),
		)
	}
	for _, candidate := range candidates {
		if paths.FileExists(candidate) {
			return candidate
		}
	}
	return ""
}

// ensure json stays referenced even if the parser changes shape.
var _ = json.Unmarshal
