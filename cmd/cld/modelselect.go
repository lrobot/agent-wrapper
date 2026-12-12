// cld's model selection pass: one pick per Claude Code env slot.
package main

import (
	"fmt"
	"strings"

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

	chosen := map[string]string{}
	ctx := map[string]int64{}
	byID := map[string]picker.Model{}
	for _, m := range models {
		byID[m.ID] = m
	}

	for _, slot := range modelVars {
		current := existing.Get(slot)
		pick, err := picker.Pick(slot, models, current)
		if err != nil {
			return err
		}
		if pick == "" {
			pick = current
		}
		if pick == "" {
			pick = models[0].ID
		}
		chosen[slot] = pick
		if window := picker.ResolveContext(inst, pick, byID[pick]); window > 0 {
			ctx[pick] = window
		}
	}

	cfg := &modelconfig.ModelConfig{Path: cfgPath, Models: chosen, Context: ctx}
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("\nSaved: %s\n", cfgPath)

	var notes []string
	for _, slot := range modelVars {
		id := chosen[slot]
		window := ctx[id]
		switch {
		case window >= 1_000_000 && !strings.HasSuffix(id, "[1m]"):
			notes = append(notes, fmt.Sprintf("  %s: %s -> %s[1m] (1M window)", slot, id, id))
		case window > 0 && window < 1_000_000:
			notes = append(notes, fmt.Sprintf("  %s: %s -> context %d", slot, id, window))
		}
	}
	if len(notes) > 0 {
		fmt.Println("Detected context windows:")
		for _, n := range notes {
			fmt.Println(n)
		}
	}
	return nil
}
