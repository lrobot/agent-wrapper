// Package catalog is the models.dev projection used for capability metadata.
//
// The catalog answers "how big is this model's window", which gateways often do
// not publish. It is consulted lazily and cached beside the other launcher
// state; a failure is never fatal because the caller can fall back to the
// client's own behaviour.
package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lrobot/cld/internal/limits"
)

// Catalog maps a model id to the limits reported across vendors.
type Catalog struct {
	rows map[string][]catalogRow
}

type catalogRow struct {
	Vendor   string
	Context  int64
	Output   int64
	Modality []string
}

var (
	catalogOnce  sync.Once
	catalogValue *Catalog
	catalogErr   error
)

// LoadCatalog reads the cached models.dev projection, downloading it once when
// absent or stale.
func LoadCatalog() (*Catalog, error) {
	catalogOnce.Do(func() {
		catalogValue, catalogErr = loadCatalogUncached()
	})
	return catalogValue, catalogErr
}

const catalogTTL = 24 * time.Hour

func loadCatalogUncached() (*Catalog, error) {
	path := catalogCachePath()
	if path == "" {
		return nil, nil
	}
	var staleCat *Catalog
	if info, err := os.Stat(path); err == nil {
		if data, rerr := os.ReadFile(path); rerr == nil {
			if cat, perr := parseCatalog(data); perr == nil {
				if time.Since(info.ModTime()) < catalogTTL {
					return cat, nil
				}
				staleCat = cat
			}
		}
	}
	url := catalogURL()
	if url == "" {
		return staleCat, nil
	}
	req, err := limits.NewJSONRequest(url, "")
	if err != nil {
		if staleCat != nil {
			return staleCat, nil
		}
		return nil, err
	}
	body, err := limits.DoRequest(req)
	if err != nil {
		if staleCat != nil {
			return staleCat, nil
		}
		return nil, err
	}
	cat, err := parseCatalog(body)
	if err != nil {
		if staleCat != nil {
			return staleCat, nil
		}
		return nil, err
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, body, 0o644)
	_ = os.Chtimes(path, time.Now(), time.Now())
	return cat, nil
}

// parseCatalog accepts the models.dev shape:
//
//	{ "<vendor>": { "models": { "<id>": { "limit": {"context","output"},
//	                    "modalities": {"input": [...]} } } } }
func parseCatalog(data []byte) (*Catalog, error) {
	var raw map[string]struct {
		Models map[string]struct {
			Limit *struct {
				Context *int64 `json:"context"`
				Output  *int64 `json:"output"`
			} `json:"limit"`
			Modalities *struct {
				Input []string `json:"input"`
			} `json:"modalities"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	cat := &Catalog{rows: make(map[string][]catalogRow, len(raw))}
	for vendor, entry := range raw {
		for id, model := range entry.Models {
			row := catalogRow{Vendor: vendor}
			if model.Limit != nil {
				if model.Limit.Context != nil {
					row.Context = *model.Limit.Context
				}
				if model.Limit.Output != nil {
					row.Output = *model.Limit.Output
				}
			}
			if model.Modalities != nil {
				row.Modality = model.Modalities.Input
			}
			cat.rows[id] = append(cat.rows[id], row)
		}
	}
	return cat, nil
}

// ContextWindow takes the mode across vendors, breaking ties toward the smaller
// value: over-estimating a window risks a context-length error mid-task, while
// under-estimating only compacts a little early.
func (c *Catalog) ContextWindow(id string) int64 {
	if c == nil {
		return 0
	}
	rows := c.rows[id]
	if len(rows) == 0 {
		return 0
	}
	counts := map[int64]int{}
	for _, r := range rows {
		if r.Context > 0 {
			counts[r.Context]++
		}
	}
	var best int64
	bestCount := -1
	for value, count := range counts {
		if count > bestCount || (count == bestCount && best != 0 && value < best) {
			best = value
			bestCount = count
		}
	}
	return best
}

// SupportsImage reports whether any vendor lists an image input modality.
func (c *Catalog) SupportsImage(id string) bool {
	if c == nil {
		return false
	}
	for _, r := range c.rows[id] {
		for _, m := range r.Modality {
			if m == "image" {
				return true
			}
		}
	}
	return false
}

// catalogCachePath is the on-disk projection.
func catalogCachePath() string {
	return filepath.Join(cacheRoot(), "ai-info", "models-dev.json")
}

func cacheRoot() string {
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".cache")
}

// catalogURL lets an offline machine skip the download entirely.
func catalogURL() string {
	if v := os.Getenv("AGENT_CATALOG_URL"); v != "" {
		return v
	}
	return "https://raw.giteeusercontent.com/lrobot/ai-info/raw/main/models-dev.json"
}
