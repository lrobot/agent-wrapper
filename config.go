// Package main: cld, a Claude Code launcher that points the CLI at a
// configured gateway.
//
// The behaviour mirrors the original TypeScript launcher: pick an instance from
// ~/.agent_instances.toml, resolve its secret, inject ANTHROPIC_* into the
// environment, then exec the real `claude` binary. Everything is in-process, so
// `yq` is no longer required.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Wire is one transport a provider type can expose.
type Wire string

const (
	WireAnthropic Wire = "anthropic"
	WireChat      Wire = "chat"
	WireResponses Wire = "responses"
)

var wireOrder = []Wire{WireAnthropic, WireChat, WireResponses}

// ProviderType is one entry from ai-info's provider-types.toml.
type ProviderType struct {
	// WireTemplates holds wire base URLs. Pi appends the operation path, so a
	// template is a base URL, never a full endpoint.
	WireTemplates map[Wire]string
	// ModelsTemplate is a complete URL; discovery does not go through an API.
	ModelsTemplate string
	SupportedWires []Wire
	DefaultWires   []Wire
	AuthDefaults   map[Wire]string
}

// ProviderTypes is the parsed provider-types.toml document.
type ProviderTypes struct {
	Version int
	Types   map[string]ProviderType
}

// ModelEntry is a per-instance model rule.
type ModelEntry struct {
	ID              string
	ModelCatalog    string
	ContextWindow   *int64
	MaxOutputTokens *int64
	ImageInput      *bool
	Reasoning       *bool
	Visible         *bool
	// CatalogID is the resolved catalog lookup key: ModelCatalog when set,
	// otherwise the model's own ID. It never changes the wire model ID.
	CatalogID string
}

// Instance is one resolved instance from ~/.agent_instances.toml.
type Instance struct {
	Name          string
	TypeName      string
	BaseURL       string
	AnthropicBase string
	SecretKeyName string
	// Enabled mirrors cld_enable. The field is opt-in: an instance that does not
	// say cld_enable = true is invisible to cld, so sharing one instance file
	// with Pi cannot accidentally hand a gateway to the launcher.
	Enabled     bool
	Wires       []Wire
	PrimaryWire Wire
	// Wires explicitly includes only enabled transports; AnthropicWire reports
	// the concrete endpoint the launcher must use.
	AnthropicWire string
	Auth          string
	ModelsURL     string
	ModelsInclude []string
	ModelsExclude []string
	ModelRules    []ModelEntry
	// LegacyExclude holds pre-v3 regex exclusions.
	LegacyExclude []string
}

// raw TOML shapes -----------------------------------------------------------

type rawProviderTypes struct {
	Version       int                        `toml:"version"`
	ProviderTypes map[string]rawProviderType `toml:"provider_types"`
}

type rawProviderType struct {
	Anthropic      string            `toml:"anthropic"`
	Chat           string            `toml:"chat"`
	Responses      string            `toml:"responses"`
	Models         string            `toml:"models"`
	SupportedWires []string          `toml:"supported_wires"`
	DefaultWires   []string          `toml:"default_wires"`
	Auth           map[string]string `toml:"auth"`
}

type rawInstancesDoc struct {
	Version   int                    `toml:"version"`
	Instances map[string]rawInstance `toml:"instances"`
}

type rawInstance struct {
	Type          string `toml:"type"`
	BaseURL       string `toml:"base_url"`
	AnthropicBase string `toml:"anthropic_base"`
	SecretKeyName string `toml:"secret_key_name"`
	ProviderName  string `toml:"provider_name"`
	// CldEnable opts this instance in to the launcher. Absent means disabled:
	// the instance file is shared with Pi, so visibility in cld has to be
	// stated rather than inherited. pi_profile is deliberately not parsed any
	// more - cld no longer filters by profile.
	CldEnable     *bool               `toml:"cld_enable"`
	Wires         []string            `toml:"wires"`
	PrimaryWire   string              `toml:"primary_wire"`
	ModelsInclude []string            `toml:"models_include"`
	ModelsExclude any                 `toml:"models_exclude"`
	Models        map[string]rawModel `toml:"models"`
	PIExclude     []string            `toml:"pi_models_exclude"`
	// Auth overrides the type default for this instance. The TS config carried
	// this as secret_use_as_auth_token; some gateways need Bearer instead.
	Auth     string                 `toml:"auth"`
	Override map[string]rawOverride `toml:"override"`
}

// rawOverride mirrors the v3 per-wire override table.
type rawOverride struct {
	BaseURL string `toml:"base_url"`
	Auth    string `toml:"auth"`
}

type rawModel struct {
	ModelCatalog    string `toml:"model_catalog"`
	ContextWindow   *int64 `toml:"context_window"`
	MaxOutputTokens *int64 `toml:"max_output_tokens"`
	ImageInput      *bool  `toml:"image_input"`
	Reasoning       *bool  `toml:"reasoning"`
	Visible         *bool  `toml:"visible"`
}

// paths ---------------------------------------------------------------------

// envOr resolves an override, then a default.
func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// InstancesPath locates the instance file. AGENT_INSTANCES_CONFIG wins, then the
// legacy AGENT_INSTANCES_YAML, then the home dotfile (toml before yaml).
func InstancesPath() (string, error) {
	if v := envOr("AGENT_INSTANCES_CONFIG", ""); v != "" {
		return v, nil
	}
	if v := envOr("AGENT_INSTANCES_YAML", ""); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	tomlPath := filepath.Join(home, ".agent_instances.toml")
	yamlPath := filepath.Join(home, ".agent_instances.yaml")
	tomlExists := fileExists(tomlPath)
	yamlExists := fileExists(yamlPath)
	switch {
	case tomlExists && yamlExists:
		return "", fmt.Errorf("ambiguous configuration: both %s and %s exist; set AGENT_INSTANCES_CONFIG or remove one", tomlPath, yamlPath)
	case tomlExists:
		return tomlPath, nil
	case yamlExists:
		return yamlPath, nil
	default:
		return tomlPath, nil
	}
}

// TypesCandidates returns the provider type search path, in priority order.
func TypesCandidates() []string {
	var out []string
	if v := envOr("AGENT_PROVIDER_TYPES", ""); v != "" {
		out = append(out, v)
	}
	cache := envOr("XDG_CACHE_HOME", "")
	if cache == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cache = filepath.Join(home, ".cache")
		}
	}
	if cache != "" {
		out = append(out, filepath.Join(cache, "ai-info", "provider-types.toml"))
	}
	return out
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// parsing -------------------------------------------------------------------

// LoadProviderTypes reads the first existing types file.
func LoadProviderTypes() (*ProviderTypes, string, error) {
	var tried []string
	for _, candidate := range TypesCandidates() {
		tried = append(tried, candidate)
		if !fileExists(candidate) {
			continue
		}
		var raw rawProviderTypes
		if _, err := toml.DecodeFile(candidate, &raw); err != nil {
			return nil, candidate, fmt.Errorf("parse %s: %w", candidate, err)
		}
		doc, err := normalizeProviderTypes(raw)
		if err != nil {
			return nil, candidate, fmt.Errorf("%s: %w", candidate, err)
		}
		return doc, candidate, nil
	}
	return nil, "", fmt.Errorf("no provider types file found (looked for %s)", strings.Join(tried, ", "))
}

func normalizeProviderTypes(raw rawProviderTypes) (*ProviderTypes, error) {
	doc := &ProviderTypes{Version: raw.Version, Types: map[string]ProviderType{}}
	if len(raw.ProviderTypes) == 0 {
		return nil, fmt.Errorf("provider_types: no types defined")
	}
	for name, r := range raw.ProviderTypes {
		t := ProviderType{
			WireTemplates: map[Wire]string{},
			AuthDefaults:  map[Wire]string{},
		}
		if r.Anthropic != "" {
			t.WireTemplates[WireAnthropic] = r.Anthropic
		}
		if r.Chat != "" {
			t.WireTemplates[WireChat] = r.Chat
		}
		if r.Responses != "" {
			t.WireTemplates[WireResponses] = r.Responses
		}
		t.ModelsTemplate = r.Models
		for _, w := range r.SupportedWires {
			wire, err := parseWire(w)
			if err != nil {
				return nil, fmt.Errorf("provider_types.%s: %w", name, err)
			}
			t.SupportedWires = append(t.SupportedWires, wire)
		}
		if len(t.SupportedWires) == 0 {
			for _, w := range wireOrder {
				if _, ok := t.WireTemplates[w]; ok {
					t.SupportedWires = append(t.SupportedWires, w)
				}
			}
		}
		for _, w := range r.DefaultWires {
			wire, err := parseWire(w)
			if err != nil {
				return nil, fmt.Errorf("provider_types.%s.default_wires: %w", name, err)
			}
			t.DefaultWires = append(t.DefaultWires, wire)
		}
		for k, v := range r.Auth {
			wire, err := parseWire(k)
			if err != nil {
				return nil, fmt.Errorf("provider_types.%s.auth: %w", name, err)
			}
			t.AuthDefaults[wire] = v
		}
		doc.Types[name] = t
	}
	return doc, nil
}

func parseWire(s string) (Wire, error) {
	switch Wire(s) {
	case WireAnthropic, WireChat, WireResponses:
		return Wire(s), nil
	}
	return "", fmt.Errorf("unknown wire %q (expected anthropic, chat, responses)", s)
}

// derive fills a template's placeholders.
func derive(template, base, anthropicBase string) string {
	out := strings.ReplaceAll(template, "{base}", base)
	out = strings.ReplaceAll(out, "{anthropic_base}", anthropicBase)
	// Collapse "//" that appears when anthropic_base is empty and the template
	// continues with a path segment. Scheme separators are preserved.
	out = collapseSlashes(out)
	return strings.TrimRight(out, "/")
}

// dupSlashes matches a run of two or more slashes that is not the "//" in a
// URL scheme, so "https://h//x" becomes "https://h/x" while "https://" survives.
var dupSlashes = regexp.MustCompile(`([^:])//+`)

func collapseSlashes(s string) string {
	for dupSlashes.MatchString(s) {
		s = dupSlashes.ReplaceAllString(s, "$1/")
	}
	return s
}

// InstanceSet is the result of reading the instance file.
//
// cld_enable is the first gate: an entry that does not ask for cld visibility is
// never resolved, so a broken type or missing wire on a Pi-only instance can
// never produce a diagnostic. Only opted-in entries are validated, and only they
// can land in Broken.
type InstanceSet struct {
	// Enabled holds the launched-able instances, keyed by name.
	Enabled map[string]*Instance
	// Disabled lists names present in the file without cld_enable = true. They are
	// remembered only so `cld <name>` can explain itself; listing stays silent
	// about them.
	Disabled []string
	// Broken holds opted-in entries that failed to resolve. These are real
	// configuration errors and do get reported.
	Broken []SkippedInstance
}

// SkippedInstance records an opted-in entry the launcher could not use. Skipping
// is not fatal: one broken instance must not hide every other instance from
// `cld --list`, which is what a fail-fast loop used to do.
type SkippedInstance struct {
	Name   string
	Reason string
}

// LoadInstances parses the instance file and resolves the enabled entries through
// their provider type, so callers get concrete endpoints.
//
// Only a missing, unreadable, or malformed file is fatal; a single unusable entry
// is reported through InstanceSet.Broken instead.
func LoadInstances(types *ProviderTypes) (*InstanceSet, error) {
	path, err := InstancesPath()
	if err != nil {
		return nil, err
	}
	if !fileExists(path) {
		return nil, fmt.Errorf("instance file not found: %s", path)
	}
	if strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml") {
		return nil, fmt.Errorf("%s: only TOML instance files are supported by this build; convert to version 3 TOML", path)
	}
	var raw rawInstancesDoc
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if raw.Version != 3 {
		return nil, fmt.Errorf("%s: version %d is not supported; this build reads version = 3", path, raw.Version)
	}

	set := &InstanceSet{Enabled: map[string]*Instance{}}
	for name, r := range raw.Instances {
		// Check the opt-in before anything else: a Pi-only entry is none of cld's
		// business, so it must not be parsed, validated, or mentioned.
		if r.CldEnable == nil || !*r.CldEnable {
			set.Disabled = append(set.Disabled, name)
			continue
		}
		inst, err := resolveInstance(name, r, types)
		if err != nil {
			set.Broken = append(set.Broken, SkippedInstance{Name: name, Reason: err.Error()})
			continue
		}
		set.Enabled[name] = inst
	}
	sort.Strings(set.Disabled)
	sort.Slice(set.Broken, func(i, j int) bool { return set.Broken[i].Name < set.Broken[j].Name })
	return set, nil
}

func resolveInstance(name string, r rawInstance, types *ProviderTypes) (*Instance, error) {
	pt, ok := types.Types[r.Type]
	if !ok {
		return nil, fmt.Errorf("instances.%s.type: unknown type %q", name, r.Type)
	}
	if strings.TrimSpace(r.BaseURL) == "" {
		return nil, fmt.Errorf("instances.%s.base_url: required", name)
	}
	base := strings.TrimRight(strings.TrimSpace(r.BaseURL), "/")

	wires := []Wire{}
	for _, w := range r.Wires {
		wire, err := parseWire(w)
		if err != nil {
			return nil, fmt.Errorf("instances.%s.wires: %w", name, err)
		}
		supported := false
		for _, s := range pt.SupportedWires {
			if s == wire {
				supported = true
				break
			}
		}
		if !supported {
			return nil, fmt.Errorf("instances.%s.wires: %s is not supported by type %q", name, wire, r.Type)
		}
		wires = append(wires, wire)
	}
	if len(wires) == 0 {
		wires = append(wires, pt.DefaultWires...)
	}
	if len(wires) == 0 {
		return nil, fmt.Errorf("instances.%s.wires: required (type %q has no default_wires)", name, r.Type)
	}

	primary := Wire("")
	if r.PrimaryWire != "" {
		w, err := parseWire(r.PrimaryWire)
		if err != nil {
			return nil, fmt.Errorf("instances.%s.primary_wire: %w", name, err)
		}
		enabled := false
		for _, e := range wires {
			if e == w {
				enabled = true
			}
		}
		if !enabled {
			return nil, fmt.Errorf("instances.%s.primary_wire: %s is not enabled", name, w)
		}
		primary = w
	}

	// cld always talks Anthropic Messages, so the anthropic wire must be on.
	anthropicOn := false
	for _, w := range wires {
		if w == WireAnthropic {
			anthropicOn = true
		}
	}
	if !anthropicOn {
		return nil, fmt.Errorf("instances.%s: cld requires the anthropic wire to be enabled", name)
	}
	anthropicTemplate, ok := pt.WireTemplates[WireAnthropic]
	if !ok {
		return nil, fmt.Errorf("instances.%s: type %q has no anthropic template", name, r.Type)
	}

	auth := pt.AuthDefaults[WireAnthropic]
	if ov, ok := r.Override["anthropic"]; ok && ov.Auth != "" {
		auth = ov.Auth
	}
	if r.Auth != "" {
		auth = r.Auth
	}
	if auth == "" {
		auth = "x-api-key"
	}
	if auth != "bearer" && auth != "x-api-key" {
		return nil, fmt.Errorf("instances.%s.auth: expected x-api-key or bearer", name)
	}

	anthropicWire := derive(anthropicTemplate, base, strings.TrimRight(r.AnthropicBase, "/"))
	if ov, ok := r.Override["anthropic"]; ok && ov.BaseURL != "" {
		anthropicWire = strings.TrimRight(ov.BaseURL, "/")
	}

	inst := &Instance{
		Name:          name,
		TypeName:      r.Type,
		BaseURL:       base,
		AnthropicBase: strings.TrimRight(r.AnthropicBase, "/"),
		SecretKeyName: firstNonEmpty(r.SecretKeyName, r.ProviderName),
		// LoadInstances only resolves opted-in entries, so reaching this point
		// already implies cld_enable = true.
		Enabled:       true,
		Wires:         wires,
		PrimaryWire:   primary,
		AnthropicWire: anthropicWire,
		Auth:          auth,
		ModelsInclude: r.ModelsInclude,
		LegacyExclude: r.PIExclude,
	}
	if pt.ModelsTemplate != "" {
		inst.ModelsURL = derive(pt.ModelsTemplate, base, strings.TrimRight(r.AnthropicBase, "/"))
	}
	inst.ModelsExclude = parsePatterns(r.ModelsExclude)

	for id, m := range r.Models {
		entry := ModelEntry{
			ID:              id,
			ModelCatalog:    m.ModelCatalog,
			ContextWindow:   m.ContextWindow,
			MaxOutputTokens: m.MaxOutputTokens,
			ImageInput:      m.ImageInput,
			Reasoning:       m.Reasoning,
			Visible:         m.Visible,
		}
		if m.ModelCatalog != "" {
			entry.CatalogID = m.ModelCatalog
		} else {
			entry.CatalogID = id
		}
		inst.ModelRules = append(inst.ModelRules, entry)
	}
	return inst, nil
}

// parsePatterns accepts either a plain array or a table with `patterns`.
func parsePatterns(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	case map[string]any:
		if p, ok := t["patterns"]; ok {
			return parsePatterns(p)
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// binDir returns the primary user bin directory, or "" when home is unknown.
func binDir() string {
	if dirs := binDirs(); len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

// binDirs returns the platform's user bin directory.
func binDirs() []string {
	var out []string
	home, err := os.UserHomeDir()
	if err != nil {
		return out
	}
	out = append(out, filepath.Join(home, ".local", "bin"))
	return out
}

// exeName appends the platform suffix.
func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}
