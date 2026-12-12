// codex model catalog generation.
//
// Codex reads a model list from the file named by model_catalog_json. Those rows
// are what its own /model menu offers, so cdx generates one per instance from the
// gateway's live /models instead of guessing slots like review_model or the
// deprecated compact_model.
//
// The entry shape is codex's ModelInfo. Four fields are load-bearing: dropping any
// of base_instructions, shell_type, supported_reasoning_levels or
// truncation_policy makes codex reject the whole file at startup ("invalid data"
// under --strict-config). supports_reasoning_summaries and
// supports_parallel_tool_calls are optional on 0.177.0 but were required by older
// builds, so they are emitted anyway.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// catalogModel is one row of the generated catalog.
type catalogModel struct {
	Slug                       string           `json:"slug"`
	DisplayName                string           `json:"display_name"`
	Description                string           `json:"description"`
	Visibility                 string           `json:"visibility"`
	Priority                   int              `json:"priority"`
	ContextWindow              int64            `json:"context_window"`
	MaxContextWindow           int64            `json:"max_context_window"`
	EffectiveContextWindowPct  int              `json:"effective_context_window_percent"`
	BaseInstructions           string           `json:"base_instructions"`
	ShellType                  string           `json:"shell_type"`
	SupportedInAPI             bool             `json:"supported_in_api"`
	SupportsReasoningSummaries bool             `json:"supports_reasoning_summaries"`
	SupportsParallelToolCalls  bool             `json:"supports_parallel_tool_calls"`
	SupportVerbosity           bool             `json:"support_verbosity"`
	InputModalities            []string         `json:"input_modalities"`
	AdditionalSpeedTiers       []string         `json:"additional_speed_tiers"`
	ServiceTiers               []string         `json:"service_tiers"`
	ExperimentalSupportedTools []string         `json:"experimental_supported_tools"`
	DefaultReasoningLevel      string           `json:"default_reasoning_level"`
	DefaultReasoningSummary    string           `json:"default_reasoning_summary"`
	SupportedReasoningLevels   []reasoningLevel `json:"supported_reasoning_levels"`
	TruncationPolicy           truncationPolicy `json:"truncation_policy"`
	AvailabilityNux            any              `json:"availability_nux"`
	Upgrade                    any              `json:"upgrade"`
}

type reasoningLevel struct {
	Description string `json:"description"`
	Effort      string `json:"effort"`
}

type truncationPolicy struct {
	Limit int    `json:"limit"`
	Mode  string `json:"mode"`
}

// codexBaseInstructions is the neutral identity codex ships. The catalog parser
// requires the field, so an empty string is not an option.
const codexBaseInstructions = "You are Codex, a coding agent. You and the user share the same workspace and collaborate to achieve the user's goals."

// defaultContextWindow is codex's assumption for an id it does not recognise.
const defaultContextWindow int64 = 128_000

// catalogPath is the generated catalog for one instance.
func catalogPath(instance string) string {
	return filepath.Join(profileDir(), profilePrefix+instance+".catalog.json")
}

// renderCatalog builds the catalog bytes for a set of model ids.
//
// `windows` carries whatever context window the caller resolved per id; a missing
// or zero entry falls back to codex's own default so a row is never emitted with a
// nonsense window.
func renderCatalog(models []string, windows map[string]int64) ([]byte, error) {
	if len(models) == 0 {
		return nil, fmt.Errorf("no models selected, so the catalog would be empty; codex rejects an empty catalog")
	}

	rows := make([]catalogModel, 0, len(models))
	seen := map[string]bool{}
	for i, id := range models {
		if !validID(id) || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate catalog ID %q", id)
		}
		seen[id] = true
		window := windows[id]
		if window <= 0 {
			window = defaultContextWindow
		}
		rows = append(rows, catalogModel{
			Slug:        id,
			DisplayName: id,
			Description: id,
			// "list" is what puts the row in the /model menu at all.
			Visibility:                 "list",
			Priority:                   1000 + i,
			ContextWindow:              window,
			MaxContextWindow:           window,
			EffectiveContextWindowPct:  95,
			BaseInstructions:           codexBaseInstructions,
			ShellType:                  "shell_command",
			SupportedInAPI:             true,
			SupportsReasoningSummaries: false,
			// Discovery supplies IDs, not capability declarations.
			SupportsParallelToolCalls:  false,
			SupportVerbosity:           false,
			InputModalities:            []string{"text"},
			AdditionalSpeedTiers:       []string{},
			ServiceTiers:               []string{},
			ExperimentalSupportedTools: []string{},
			DefaultReasoningLevel:      "none",
			DefaultReasoningSummary:    "none",
			SupportedReasoningLevels: []reasoningLevel{
				{Description: "Disable Thinking", Effort: "none"},
			},
			TruncationPolicy: truncationPolicy{Limit: 10000, Mode: "bytes"},
			AvailabilityNux:  nil,
			Upgrade:          nil,
		})
	}

	return json.MarshalIndent(struct {
		Models []catalogModel `json:"models"`
	}{Models: rows}, "", "  ")
}

// writeCatalog generates or refreshes the catalog and returns its path. The file is
// only rewritten when the bytes change, matching writeProfile.
func writeCatalog(instance string, models []string, windows map[string]int64) (string, error) {
	content, err := renderCatalog(models, windows)
	if err != nil {
		return "", err
	}

	dir := profileDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	path := catalogPath(instance)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(content) {
		return path, nil
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}
