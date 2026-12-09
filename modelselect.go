// modelselect.go: interactive model picker.
//
// Flow: fetch the gateway's /models, let the user pick a model per slot, resolve
// each model's context window, then persist. fzf is used when present (matching
// the original behaviour); otherwise a numbered menu keeps it dependency-free.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// liveModel is one entry from a gateway /models response.
type liveModel struct {
	ID            string
	ContextWindow int64
	MaxTokens     int64
}

// RunModelSelect performs one selection pass for an instance.
func RunModelSelect(inst *Instance, cfgPath string) error {
	fmt.Printf("=== Model select for instance: %s (type: %s) ===\n", inst.Name, inst.TypeName)

	secret := GetSecret(inst.SecretKeyName)
	models, source, warn := fetchModels(inst, secret.Value)
	if warn != "" {
		fmt.Printf("(%s)\n", warn)
	}
	if len(models) == 0 {
		return fmt.Errorf("no models available for instance %q (live query failed and no static list is defined)", inst.Name)
	}
	fmt.Printf("Available models for %s (source: %s, %d total):\n", inst.Name, source, len(models))

	existing, err := LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	if fileExists(cfgPath) {
		fmt.Printf("Loaded existing config: %s (press Enter to keep the current value)\n", cfgPath)
	}

	chosen := map[string]string{}
	ctx := map[string]int64{}
	byID := map[string]liveModel{}
	for _, m := range models {
		byID[m.ID] = m
	}

	for _, slot := range modelVars {
		current := existing.Get(slot)
		pick, err := pickModel(slot, models, current)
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
		if window := resolveContext(inst, pick, byID[pick]); window > 0 {
			ctx[pick] = window
		}
	}

	cfg := &ModelConfig{Path: cfgPath, Models: chosen, Context: ctx}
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

// pickModel returns the chosen id, "" to keep the current value, or an error.
func pickModel(slot string, models []liveModel, current string) (string, error) {
	// fzf draws on the terminal, so it is only usable when stdin is a TTY.
	// Piped invocations (scripts, tests) fall back to the numbered menu.
	useFzf := findInPath("fzf") != "" && isTerminal(os.Stdin)
	if useFzf {
		lines := make([]string, 0, len(models)+1)
		for _, m := range models {
			lines = append(lines, m.ID)
		}
		lines = append(lines, "* enter a custom model id manually")
		out, err := runFzf(lines, slot, current)
		if err != nil {
			return "", err
		}
		if out == "" {
			return "", nil
		}
		if out == "* enter a custom model id manually" {
			return promptLine(fmt.Sprintf("  enter custom model id for %s: ", slot)), nil
		}
		return out, nil
	}

	for i, m := range models {
		fmt.Printf("  %2d) %s\n", i+1, m.ID)
	}
	fmt.Println("   0) enter a custom model id manually")
	answer := promptLine(fmt.Sprintf("Select model for %s [current: %s] (number, or blank to keep '%s'): ",
		slot, orNone(current), orNone(current)))
	answer = strings.TrimSpace(answer)
	switch {
	case answer == "":
		return "", nil
	case answer == "0":
		return promptLine(fmt.Sprintf("  enter custom model id for %s: ", slot)), nil
	default:
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(models) {
			return models[n-1].ID, nil
		}
		return answer, nil
	}
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func runFzf(lines []string, slot, current string) (string, error) {
	cmd := exec.Command("fzf", "--height=60%", "--layout=reverse", "--border",
		"--prompt="+slot+" > ", "--query="+current)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		// Esc produces a non-zero exit; treat it as "keep current".
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

func promptLine(prompt string) string {
	fmt.Print(prompt)
	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	return strings.TrimRight(line, "\r\n")
}

// fetchModels queries the gateway, falling back to the instance's declared rules.
func fetchModels(inst *Instance, apiKey string) ([]liveModel, string, string) {
	if inst.ModelsURL != "" && apiKey != "" {
		if models, err := fetchLiveModels(inst.ModelsURL, apiKey); err == nil && len(models) > 0 {
			return filterModels(inst, models), "live /models", ""
		} else if err != nil {
			return staticModels(inst), "declared model rules", fmt.Sprintf("live model list unavailable: %v", err)
		}
	}
	if apiKey == "" {
		return staticModels(inst), "declared model rules", "no API key available, so the live list was not queried"
	}
	return staticModels(inst), "declared model rules", ""
}

// staticModels turns declared model rules into pickable entries.
func staticModels(inst *Instance) []liveModel {
	out := make([]liveModel, 0, len(inst.ModelRules))
	for _, r := range inst.ModelRules {
		out = append(out, liveModel{ID: r.ID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// filterModels applies the instance's include/exclude patterns.
func filterModels(inst *Instance, models []liveModel) []liveModel {
	if len(inst.ModelsInclude) == 0 && len(inst.ModelsExclude) == 0 {
		return models
	}
	out := make([]liveModel, 0, len(models))
	for _, m := range models {
		if len(inst.ModelsInclude) > 0 && !matchesAny(inst.ModelsInclude, m.ID) {
			continue
		}
		if matchesAny(inst.ModelsExclude, m.ID) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// matchesAny reports whether any pattern matches (only `*` is special).
func matchesAny(patterns []string, value string) bool {
	for _, p := range patterns {
		if globMatch(p, value) {
			return true
		}
	}
	return false
}

// globMatch implements the same minimal glob used by the TS build: `*` matches
// any run of characters, everything else is literal.
func globMatch(pattern, value string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == value
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(value, parts[0]) {
		return false
	}
	value = value[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		idx := strings.Index(value, parts[i])
		if idx < 0 {
			return false
		}
		value = value[idx+len(parts[i]):]
	}
	last := parts[len(parts)-1]
	return strings.HasSuffix(value, last)
}

// resolveContext decides a model's context window.
//
// Order: explicit rule override > live /models value > catalog row named by the
// rule's model_catalog > model_limits default. Gateways frequently publish no
// limits at all (gzlangze returns ids only), so the catalog step is what makes
// the window correct there rather than guessed.
func resolveContext(inst *Instance, id string, live liveModel) int64 {
	var catalogID string
	for _, r := range inst.ModelRules {
		if r.ID != id {
			continue
		}
		if r.ContextWindow != nil && *r.ContextWindow > 0 {
			return *r.ContextWindow
		}
		catalogID = r.CatalogID
	}
	if live.ContextWindow > 0 {
		return live.ContextWindow
	}
	if catalogID == "" {
		catalogID = id
	}
	if catalog, err := LoadCatalog(); err == nil && catalog != nil {
		if window := catalog.ContextWindow(catalogID); window > 0 {
			return window
		}
	}
	limits, err := LoadModelLimits()
	if err != nil {
		return 0
	}
	return limits.Resolve(inst.TypeName, id)
}

// fetchLiveModels performs the /models request and normalises the response.
//
// Gateways spell the same two facts differently, so every known spelling is
// accepted: a provider that publishes its limits must not be downgraded to the
// placeholder just because it used a different field name.
func fetchLiveModels(url, apiKey string) ([]liveModel, error) {
	req, err := newJSONRequest(url, apiKey)
	if err != nil {
		return nil, err
	}
	body, err := doRequest(req)
	if err != nil {
		return nil, err
	}
	var parsed modelsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse /models response: %w", err)
	}
	out := make([]liveModel, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		entry := liveModel{ID: m.ID}
		entry.ContextWindow = firstPositive(
			m.ContextLength, m.MaxInputTokens, m.ContextWindow,
			valueOrZero(m.TokenLimits, func(t tokenLimits) int64 { return ptrValue(t.ContextWindow) }),
			valueOrZero(m.TokenLimits, func(t tokenLimits) int64 { return ptrValue(t.MaxInputTokenLength) }),
		)
		entry.MaxTokens = firstPositive(
			valueOrZero(m.TopProvider, func(t topProvider) int64 { return ptrValue(t.MaxCompletionTokens) }),
			m.MaxTokens, m.MaxOutputTokens,
			valueOrZero(m.TokenLimits, func(t tokenLimits) int64 { return ptrValue(t.MaxOutputTokenLength) }),
		)
		out = append(out, entry)
	}
	return out, nil
}

type modelsResponse struct {
	Data []struct {
		ID              string       `json:"id"`
		ContextLength   int64        `json:"context_length"`
		MaxInputTokens  int64        `json:"max_input_tokens"`
		ContextWindow   int64        `json:"context_window"`
		MaxTokens       int64        `json:"max_tokens"`
		MaxOutputTokens int64        `json:"max_output_tokens"`
		TopProvider     *topProvider `json:"top_provider"`
		TokenLimits     *tokenLimits `json:"token_limits"`
	} `json:"data"`
}

type topProvider struct {
	MaxCompletionTokens *int64 `json:"max_completion_tokens"`
}

type tokenLimits struct {
	ContextWindow        *int64 `json:"context_window"`
	MaxInputTokenLength  *int64 `json:"max_input_token_length"`
	MaxOutputTokenLength *int64 `json:"max_output_token_length"`
}

// firstPositive returns the first value greater than zero.
func firstPositive(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func ptrValue(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// valueOrZero safely reads a nested struct that may be absent.
func valueOrZero[T any](ptr *T, get func(T) int64) int64 {
	if ptr == nil {
		return 0
	}
	return get(*ptr)
}
