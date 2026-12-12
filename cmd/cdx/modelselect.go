// cdx's model selection pass: one model for the whole session.
//
// Codex takes a single -m model rather than a per-slot family, so the picker runs
// once and the choice lands in cdx.<instance>.toml.
package main

import (
	"fmt"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/modelconfig"
	"github.com/lrobot/cld/internal/paths"
	"github.com/lrobot/cld/internal/picker"
	"github.com/lrobot/cld/internal/secret"
)

// RunModelSelect performs one selection pass for an instance.
func RunModelSelect(inst *instances.Instance, cfgPath string) error {
	fmt.Printf("=== Model select for instance: %s (type: %s) ===\n", inst.Name, inst.TypeName)

	sec := secret.Get(inst.SecretKeyName)
	models, source, warn := picker.FetchModels(inst, sec.Value)
	if warn != "" {
		fmt.Printf("(%s)\n", warn)
	}
	if len(models) == 0 {
		return fmt.Errorf("no models available for instance %q (live query failed and no static list is defined)", inst.Name)
	}
	fmt.Printf("Available models for %s (source: %s, %d total):\n", inst.Name, source, len(models))

	existing, err := modelconfig.LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	if paths.FileExists(cfgPath) {
		fmt.Printf("Loaded existing config: %s (press Enter to keep the current value)\n", cfgPath)
	}

	current := existing.Get("model")
	pick, err := picker.Pick("model", models, current)
	if err != nil {
		return err
	}
	if pick == "" {
		pick = current
	}
	if pick == "" {
		pick = models[0].ID
	}

	chosen := map[string]string{"model": pick}
	ctx := map[string]int64{}
	if window := picker.ResolveContext(inst, pick, picker.Model{ID: pick}); window > 0 {
		ctx[pick] = window
	}

	cfg := &modelconfig.ModelConfig{Path: cfgPath, Models: chosen, Context: ctx}
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("\nSaved: %s\n", cfgPath)
	if window := ctx[pick]; window > 0 {
		fmt.Printf("Detected context window: %s -> %d\n", pick, window)
	}
	return nil
}
