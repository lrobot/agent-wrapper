package main

import (
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/modelconfig"
	"github.com/lrobot/cld/internal/picker"
	"github.com/lrobot/cld/internal/secret"
)

func RunModelSelect(inst *instances.Instance, cfgPath string) error {
	if !picker.IsTerminal(os.Stdin) {
		return fmt.Errorf("model selection needs an interactive terminal; run cdx %s _modelselect directly", inst.Name)
	}
	sec := secret.Get(inst.SecretKeyName)
	if sec.Value == "" {
		return fmt.Errorf("no API key for instance %q: %s", inst.Name, sec.Reason)
	}
	return selectCatalog(inst, cfgPath, sec.Value, picker.PickMany)
}

func selectCatalog(inst *instances.Instance, cfgPath, key string, pick func([]picker.Model, []string) ([]string, error)) error {
	if inst.ModelsURL == "" {
		return fmt.Errorf("no /models URL configured for instance %q", inst.Name)
	}
	live, err := picker.FetchLive(inst.ModelsURL, key)
	if err != nil {
		return fmt.Errorf("query /models for %q: %w", inst.Name, err)
	}
	var options []picker.Model
	byID := map[string]picker.Model{}
	for _, m := range live {
		if !validID(m.ID) {
			continue
		}
		if _, duplicate := byID[m.ID]; !duplicate {
			options = append(options, m)
			byID[m.ID] = m
		}
	}
	if len(options) == 0 {
		return fmt.Errorf("/models returned no selectable models for instance %q", inst.Name)
	}
	cfg, err := modelconfig.LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	fmt.Printf("Select from %d live models for %s. The first selected model is the startup default.\n", len(options), inst.Name)
	chosen, err := pick(options, cfg.CodexCatalog())
	if err != nil {
		return err
	}
	if len(chosen) == 0 {
		if len(cfg.CodexCatalog()) == 0 {
			return fmt.Errorf("no models selected; nothing saved")
		}
		fmt.Println("Catalog unchanged.")
		return nil
	}
	ctx := map[string]int64{}
	seen := map[string]bool{}
	for _, id := range chosen {
		m, ok := byID[id]
		if !ok || seen[id] {
			return fmt.Errorf("invalid catalog selection %q", id)
		}
		seen[id] = true
		if w := picker.ResolveContext(inst, id, m); w > 0 {
			ctx[id] = w
		}
	}
	cfg = &modelconfig.ModelConfig{Path: cfgPath, Catalog: chosen, Context: ctx}
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("Saved %d models to %s (default: %s).\n", len(chosen), cfgPath, chosen[0])
	return nil
}

func validID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && strings.IndexFunc(id, unicode.IsControl) < 0
}
