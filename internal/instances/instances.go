// Package instances reads ~/.agent_instances.toml and resolves each entry through
// its provider type into concrete endpoints.
//
// It is deliberately launcher-neutral: cld and cdx share the file with Pi, and
// each launcher declares which opt-in flag makes an entry visible to it. The
// visibility gate runs before any per-entry validation, so an entry that never
// opted in cannot produce a diagnostic even when its type is unusable.
package instances

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/lrobot/cld/internal/paths"
)

// Wire is one transport a provider type can expose.
type Wire string

const (
	WireAnthropic Wire = "anthropic"
	WireChat      Wire = "chat"
	WireResponses Wire = "responses"
)

var wireOrder = []Wire{WireAnthropic, WireChat, WireResponses}

// UsageSpec defines how a provider type queries quota/usage/balance.
type UsageSpec struct {
	Adapter      string
	Method       string
	URL          string
	Auth         string
	Headers      map[string]string
	BalancePath  string
	TotalPath    string
	UsedPath     string
	UnitPath     string
	Unit         string
	IsActivePath string
}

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
	Usage          UsageSpec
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
	// CldEnabled/CodexEnabled mirror the two opt-in flags. Both are recorded so
	// a launcher can explain a name it refuses, without re-deriving the gate.
	CldEnabled   bool
	CodexEnabled bool
	Wires        []Wire
	PrimaryWire  Wire
	// Wires explicitly includes only enabled transports. AnthropicWire,
	// ChatWire, and ResponsesWire report the concrete endpoints for each enabled
	// wire; empty means the instance does not enable that wire.
	AnthropicWire  string
	ChatWire       string
	ResponsesWire  string
	Auth           string
	WireAuth       map[Wire]string
	DiscoveryProxy string
	ModelsURL      string
	ModelsInclude []string
	ModelsExclude []string
	ModelRules    []ModelEntry
	// LegacyExclude holds pre-v3 regex exclusions.
	LegacyExclude []string

	// Usage query configuration (resolved from provider_types.<type>.usage +
	// flat instance usage_* overrides).
	UsageEnabled  bool
	UsageAdapter  string
	UsageMethod   string
	UsageURL      string
	UsageAuth     string
	UsageProxy    string
	UsageTokenCmd string
	UsageSpec     UsageSpec
}

// raw TOML shapes -----------------------------------------------------------

// RawProviderTypes is the exported shape of provider-types.toml, used by tests
// and by callers that build a table in memory.
type RawProviderTypes struct {
	Version       int                        `toml:"version"`
	ProviderTypes map[string]RawProviderType `toml:"provider_types"`
}

// RawUsageSpec is the optional [provider_types.<type>.usage] table.
type RawUsageSpec struct {
	Adapter      string            `toml:"adapter"`
	Method       string            `toml:"method"`
	URL          string            `toml:"url"`
	Auth         string            `toml:"auth"`
	Headers      map[string]string `toml:"headers"`
	BalancePath  string            `toml:"balance_path"`
	TotalPath    string            `toml:"total_path"`
	UsedPath     string            `toml:"used_path"`
	UnitPath     string            `toml:"unit_path"`
	Unit         string            `toml:"unit"`
	IsActivePath string            `toml:"is_active_path"`
}

// RawProviderType is one entry of RawProviderTypes.
type RawProviderType struct {
	Extends        string            `toml:"extends"`
	Anthropic      string            `toml:"anthropic"`
	Chat           string            `toml:"chat"`
	Responses      string            `toml:"responses"`
	Models         string            `toml:"models"`
	SupportedWires []string          `toml:"supported_wires"`
	DefaultWires   []string          `toml:"default_wires"`
	Auth           map[string]string `toml:"auth"`
	Usage          RawUsageSpec      `toml:"usage"`
}

type rawInstancesDoc struct {
	Version   int                    `toml:"version"`
	Defaults  rawDefaults            `toml:"defaults"`
	Instances map[string]RawInstance `toml:"instances"`
}

// rawDefaults is the file-level [defaults] table. Both keys are opt-in: an absent
// key means "do not add the flag", so upgrading never silently loosens a
// permission gate.
type rawDefaults struct {
	// CldSkipPermissions adds --dangerously-skip-permissions to cld launches.
	CldSkipPermissions *bool `toml:"cld_skip_permissions"`
	// CdxBypassApprovals adds --dangerously-bypass-approvals-and-sandbox to cdx
	// launches. It skips the sandbox as well as the prompts, which is why it is a
	// separate key rather than sharing cld's.
	CdxBypassApprovals *bool `toml:"cdx_bypass_approvals"`
}

// Defaults is the resolved [defaults] table.
type Defaults struct {
	CldSkipPermissions bool
	CdxBypassApprovals bool
}

type RawInstance struct {
	Type          string `toml:"type"`
	BaseURL       string `toml:"base_url"`
	AnthropicBase string `toml:"anthropic_base"`
	SecretKeyName string `toml:"secret_key_name"`
	ProviderName  string `toml:"provider_name"`
	// CldEnable and CodexEnable opt this instance in to a specific launcher.
	// Absent means disabled: the instance file is shared with Pi, so visibility
	// has to be stated rather than inherited. pi_profile and pi_wires are
	// Pi-only registration controls and are not used by cld/cdx.
	GlobalDisable *bool               `toml:"global_disable"`
	CldEnable     *bool               `toml:"cld_enable"`
	CodexEnable   *bool               `toml:"codex_enable"`
	Wires         []string            `toml:"wires"`
	PiWires       []string            `toml:"pi_wires"`
	PrimaryWire   string              `toml:"primary_wire"`
	ModelsInclude []string            `toml:"models_include"`
	ModelsExclude any                 `toml:"models_exclude"`
	Models        map[string]rawModel `toml:"models"`
	PIExclude     []string            `toml:"pi_models_exclude"`
	// Auth overrides the type default for this instance. The TS config carried
	// this as secret_use_as_auth_token; some gateways need Bearer instead.
	Auth           string                 `toml:"auth"`
	DiscoveryProxy string                 `toml:"discovery_proxy"`
	Override       map[string]RawOverride `toml:"override"`

	// Usage query fields (flat instance-level configuration & overrides).
	UsageEnable   *bool  `toml:"usage_enable"`
	UsageAdapter  string `toml:"usage_adapter"`
	UsageMethod   string `toml:"usage_method"`
	UsageURL      string `toml:"usage_url"`
	UsageAuth     string `toml:"usage_auth"`
	UsageProxy    string `toml:"usage_proxy"`
	UsageTokenCmd string `toml:"usage_token_cmd"`
}

// rawOverride mirrors the v3 per-wire override table.
// RawOverride mirrors the v3 per-wire override table.
type RawOverride struct {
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

// InstancesPath locates the instance file. AGENT_INSTANCES_CONFIG wins, then the
// legacy AGENT_INSTANCES_YAML, then the home dotfile (toml before yaml).
func InstancesPath() (string, error) {
	if v := paths.EnvOr("AGENT_INSTANCES_CONFIG", ""); v != "" {
		return v, nil
	}
	if v := paths.EnvOr("AGENT_INSTANCES_YAML", ""); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	tomlPath := filepath.Join(home, ".agent_instances.toml")
	yamlPath := filepath.Join(home, ".agent_instances.yaml")
	tomlExists := paths.FileExists(tomlPath)
	yamlExists := paths.FileExists(yamlPath)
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
	if v := paths.EnvOr("AGENT_PROVIDER_TYPES", ""); v != "" {
		out = append(out, v)
	}
	cache := paths.EnvOr("XDG_CACHE_HOME", "")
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

// parsing -------------------------------------------------------------------

const (
	// DefaultProviderTypesURL is the upstream ai-info provider-types.toml URL.
	DefaultProviderTypesURL = "https://raw.giteeusercontent.com/lrobot/ai-info/raw/main/provider-types.toml"
	providerTypesTTL        = 24 * time.Hour
)

func providerTypesURL() string {
	if v := paths.EnvOr("AGENT_PROVIDER_TYPES_URL", ""); v != "" {
		return v
	}
	return DefaultProviderTypesURL
}

func decodeProviderTypesBytes(data []byte, source string) (*ProviderTypes, error) {
	var raw RawProviderTypes
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	doc, err := NormalizeProviderTypes(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	return doc, nil
}

func fetchProviderTypes(url string) ([]byte, *ProviderTypes, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, err
	}
	doc, err := decodeProviderTypesBytes(body, url)
	if err != nil {
		return nil, nil, err
	}
	return body, doc, nil
}

// LoadProviderTypes reads the provider types file from AGENT_PROVIDER_TYPES if
// set, or from ~/.cache/ai-info/provider-types.toml (downloading and caching
// from DefaultProviderTypesURL when absent or stale).
func LoadProviderTypes() (*ProviderTypes, string, error) {
	if explicit := paths.EnvOr("AGENT_PROVIDER_TYPES", ""); explicit != "" {
		data, err := os.ReadFile(explicit)
		if err != nil {
			return nil, explicit, fmt.Errorf("read %s: %w", explicit, err)
		}
		doc, err := decodeProviderTypesBytes(data, explicit)
		return doc, explicit, err
	}

	candidates := TypesCandidates()
	if len(candidates) == 0 {
		return nil, "", fmt.Errorf("no provider types cache path available")
	}
	cachePath := candidates[0]

	var staleDoc *ProviderTypes
	if info, err := os.Stat(cachePath); err == nil {
		if data, rerr := os.ReadFile(cachePath); rerr == nil {
			if doc, derr := decodeProviderTypesBytes(data, cachePath); derr == nil {
				if time.Since(info.ModTime()) < providerTypesTTL {
					return doc, cachePath, nil
				}
				staleDoc = doc
			}
		}
	}

	url := providerTypesURL()
	if body, doc, err := fetchProviderTypes(url); err == nil {
		_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
		_ = os.WriteFile(cachePath, body, 0o644)
		now := time.Now()
		_ = os.Chtimes(cachePath, now, now)
		return doc, cachePath, nil
	} else if staleDoc != nil {
		return staleDoc, cachePath, nil
	} else {
		return nil, "", fmt.Errorf("no provider types file found at %s and download from %s failed: %w", cachePath, url, err)
	}
}

func resolveRawTypeInheritance(rawMap map[string]RawProviderType, name string, visiting map[string]bool, cache map[string]RawProviderType) (RawProviderType, error) {
	if r, ok := cache[name]; ok {
		return r, nil
	}
	if visiting[name] {
		return RawProviderType{}, fmt.Errorf("provider_types.%s.extends: inheritance cycle detected", name)
	}
	r, ok := rawMap[name]
	if !ok {
		return RawProviderType{}, fmt.Errorf("provider_types.%s: missing type", name)
	}
	if r.Extends == "" {
		cache[name] = r
		return r, nil
	}
	if _, ok := rawMap[r.Extends]; !ok {
		return RawProviderType{}, fmt.Errorf("provider_types.%s.extends: unknown type %q", name, r.Extends)
	}
	visiting[name] = true
	parent, err := resolveRawTypeInheritance(rawMap, r.Extends, visiting, cache)
	delete(visiting, name)
	if err != nil {
		return RawProviderType{}, err
	}

	merged := parent
	if r.Anthropic != "" {
		merged.Anthropic = r.Anthropic
	}
	if r.Chat != "" {
		merged.Chat = r.Chat
	}
	if r.Responses != "" {
		merged.Responses = r.Responses
	}
	if r.Models != "" {
		merged.Models = r.Models
	}
	if len(r.SupportedWires) > 0 {
		merged.SupportedWires = r.SupportedWires
	}
	if len(r.DefaultWires) > 0 {
		merged.DefaultWires = r.DefaultWires
	}
	if len(r.Auth) > 0 {
		mergedAuth := make(map[string]string, len(parent.Auth)+len(r.Auth))
		for k, v := range parent.Auth {
			mergedAuth[k] = v
		}
		for k, v := range r.Auth {
			mergedAuth[k] = v
		}
		merged.Auth = mergedAuth
	}
	if r.Usage.Adapter != "" {
		merged.Usage.Adapter = r.Usage.Adapter
	}
	if r.Usage.Method != "" {
		merged.Usage.Method = r.Usage.Method
	}
	if r.Usage.URL != "" {
		merged.Usage.URL = r.Usage.URL
	}
	if r.Usage.Auth != "" {
		merged.Usage.Auth = r.Usage.Auth
	}
	if len(r.Usage.Headers) > 0 {
		merged.Usage.Headers = r.Usage.Headers
	}
	if r.Usage.BalancePath != "" {
		merged.Usage.BalancePath = r.Usage.BalancePath
	}
	if r.Usage.TotalPath != "" {
		merged.Usage.TotalPath = r.Usage.TotalPath
	}
	if r.Usage.UsedPath != "" {
		merged.Usage.UsedPath = r.Usage.UsedPath
	}
	if r.Usage.UnitPath != "" {
		merged.Usage.UnitPath = r.Usage.UnitPath
	}
	if r.Usage.Unit != "" {
		merged.Usage.Unit = r.Usage.Unit
	}
	if r.Usage.IsActivePath != "" {
		merged.Usage.IsActivePath = r.Usage.IsActivePath
	}
	merged.Extends = ""
	cache[name] = merged
	return merged, nil
}

// NormalizeProviderTypes validates and normalizes a raw types table.
func NormalizeProviderTypes(raw RawProviderTypes) (*ProviderTypes, error) {
	doc := &ProviderTypes{Version: raw.Version, Types: map[string]ProviderType{}}
	if len(raw.ProviderTypes) == 0 {
		return nil, fmt.Errorf("provider_types: no types defined")
	}
	resolvedCache := map[string]RawProviderType{}
	visiting := map[string]bool{}
	for name := range raw.ProviderTypes {
		r, err := resolveRawTypeInheritance(raw.ProviderTypes, name, visiting, resolvedCache)
		if err != nil {
			return nil, err
		}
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
		t.Usage = UsageSpec{
			Adapter:      strings.TrimSpace(r.Usage.Adapter),
			Method:       strings.TrimSpace(r.Usage.Method),
			URL:          strings.TrimSpace(r.Usage.URL),
			Auth:         strings.TrimSpace(r.Usage.Auth),
			Headers:      r.Usage.Headers,
			BalancePath:  strings.TrimSpace(r.Usage.BalancePath),
			TotalPath:    strings.TrimSpace(r.Usage.TotalPath),
			UsedPath:     strings.TrimSpace(r.Usage.UsedPath),
			UnitPath:     strings.TrimSpace(r.Usage.UnitPath),
			Unit:         strings.TrimSpace(r.Usage.Unit),
			IsActivePath: strings.TrimSpace(r.Usage.IsActivePath),
		}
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
	// GlobalDisabled lists names with global_disable = true. They are skipped
	// before any tool opt-in gate or validation across all tools, and remembered
	// only so launchers can refuse an explicit name instead of falling through
	// to official mode.
	GlobalDisabled []string
	// Broken holds opted-in entries that failed to resolve. These are real
	// configuration errors and do get reported.
	Broken []SkippedInstance
	// Defaults carries the file-level [defaults] table, already resolved to plain
	// booleans so callers never deal with nil.
	Defaults Defaults
}

// SkippedInstance records an opted-in entry the launcher could not use. Skipping
// is not fatal: one broken instance must not hide every other instance from
// `cld --list`, which is what a fail-fast loop used to do.
type SkippedInstance struct {
	Name   string
	Reason string
}

// LoadInstances parses the instance file and resolves the entries the launcher
// opted in to, so callers get concrete endpoints.
//
// `visible` decides which raw entries belong to this launcher - cld checks
// cld_enable, cdx checks codex_enable. It runs before anything else: an entry that
// did not opt in is not parsed, not validated, and not mentioned, so a Pi-only
// instance with a broken type stays silent.
//
// Only a missing, unreadable, or malformed file is fatal; a single unusable entry
// is reported through InstanceSet.Broken instead.
func LoadInstances(types *ProviderTypes, visible func(RawInstance) bool) (*InstanceSet, error) {
	return loadInstancesWithOptions(types, visible, false)
}

// LoadAllInstances loads every instance in the file, including chat-only ones
// that cld and cdx ignore. Intended for tools such as agent_server.
func LoadAllInstances(types *ProviderTypes) (*InstanceSet, error) {
	return loadInstancesWithOptions(types, func(RawInstance) bool { return true }, true)
}

func loadInstancesWithOptions(types *ProviderTypes, visible func(RawInstance) bool, allowChatOnly bool) (*InstanceSet, error) {
	path, err := InstancesPath()
	if err != nil {
		return nil, err
	}
	if !paths.FileExists(path) {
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

	set := &InstanceSet{
		Enabled: map[string]*Instance{},
		Defaults: Defaults{
			CldSkipPermissions: raw.Defaults.CldSkipPermissions != nil && *raw.Defaults.CldSkipPermissions,
			CdxBypassApprovals: raw.Defaults.CdxBypassApprovals != nil && *raw.Defaults.CdxBypassApprovals,
		},
	}
	for name, r := range raw.Instances {
		// global_disable takes precedence over every tool opt-in flag and skips
		// validation entirely across cld, cdx, agusage, and agent_server.
		if r.GlobalDisable != nil && *r.GlobalDisable {
			set.GlobalDisabled = append(set.GlobalDisabled, name)
			continue
		}
		// The opt-in gate runs before any validation: an entry this launcher was
		// never asked to use must stay entirely invisible.
		if !visible(r) {
			set.Disabled = append(set.Disabled, name)
			continue
		}
		inst, err := resolveInstanceWithOptions(name, r, types, allowChatOnly)
		if err != nil {
			set.Broken = append(set.Broken, SkippedInstance{Name: name, Reason: err.Error()})
			continue
		}
		set.Enabled[name] = inst
	}
	sort.Strings(set.Disabled)
	sort.Strings(set.GlobalDisabled)
	sort.Slice(set.Broken, func(i, j int) bool { return set.Broken[i].Name < set.Broken[j].Name })
	return set, nil
}

func resolveInstance(name string, r RawInstance, types *ProviderTypes) (*Instance, error) {
	return resolveInstanceWithOptions(name, r, types, false)
}

func resolveInstanceWithOptions(name string, r RawInstance, types *ProviderTypes, allowChatOnly bool) (*Instance, error) {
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

	anthropicOn := false
	chatOn := false
	responsesOn := false
	for _, w := range wires {
		switch w {
		case WireAnthropic:
			anthropicOn = true
		case WireChat:
			chatOn = true
		case WireResponses:
			responsesOn = true
		}
	}
	usageEnabled := r.UsageEnable != nil && *r.UsageEnable
	if !anthropicOn && !responsesOn && !usageEnabled && !(allowChatOnly && chatOn) {
		return nil, fmt.Errorf("instances.%s: needs the anthropic wire (cld) or the responses wire (cdx); neither is enabled", name)
	}

	wireAuth := make(map[Wire]string, len(wires))
	for _, w := range wires {
		defaultAuth := "bearer"
		if w == WireAnthropic {
			defaultAuth = "x-api-key"
		}
		a := pt.AuthDefaults[w]
		if w == WireAnthropic && r.Auth != "" {
			a = r.Auth
		}
		if ov, ok := r.Override[string(w)]; ok && ov.Auth != "" {
			a = ov.Auth
		}
		if a == "" {
			a = defaultAuth
		}
		if a != "bearer" && a != "x-api-key" {
			return nil, fmt.Errorf("instances.%s.auth: expected x-api-key or bearer", name)
		}
		wireAuth[w] = a
	}

	// Auth is resolved against whichever wire this instance offers, preferring
	// anthropic when both exist because that is what cld reads.
	authWire := WireAnthropic
	if !anthropicOn {
		if responsesOn {
			authWire = WireResponses
		} else {
			authWire = WireChat
		}
	}
	auth := wireAuth[authWire]
	if auth == "" {
		auth = "x-api-key"
	}

	anthropicWire := ""
	if anthropicOn {
		tpl, ok := pt.WireTemplates[WireAnthropic]
		if !ok {
			return nil, fmt.Errorf("instances.%s: type %q has no anthropic template", name, r.Type)
		}
		anthropicWire = derive(tpl, base, strings.TrimRight(r.AnthropicBase, "/"))
		if ov, ok := r.Override["anthropic"]; ok && ov.BaseURL != "" {
			anthropicWire = strings.TrimRight(ov.BaseURL, "/")
		}
	}

	chatWire := ""
	if chatOn {
		tpl, ok := pt.WireTemplates[WireChat]
		if !ok {
			return nil, fmt.Errorf("instances.%s: type %q has no chat template", name, r.Type)
		}
		chatWire = derive(tpl, base, strings.TrimRight(r.AnthropicBase, "/"))
		if ov, ok := r.Override["chat"]; ok && ov.BaseURL != "" {
			chatWire = strings.TrimRight(ov.BaseURL, "/")
		}
	}

	responsesWire := ""
	if responsesOn {
		tpl, ok := pt.WireTemplates[WireResponses]
		if !ok {
			return nil, fmt.Errorf("instances.%s: type %q has no responses template", name, r.Type)
		}
		responsesWire = derive(tpl, base, strings.TrimRight(r.AnthropicBase, "/"))
		if ov, ok := r.Override["responses"]; ok && ov.BaseURL != "" {
			responsesWire = strings.TrimRight(ov.BaseURL, "/")
		}
	}

	usageURL := firstNonEmpty(strings.TrimSpace(r.UsageURL), pt.Usage.URL)
	if usageURL != "" {
		usageURL = derive(usageURL, base, strings.TrimRight(r.AnthropicBase, "/"))
	}

	inst := &Instance{
		Name:           name,
		TypeName:       r.Type,
		BaseURL:        base,
		AnthropicBase:  strings.TrimRight(r.AnthropicBase, "/"),
		SecretKeyName:  firstNonEmpty(r.SecretKeyName, r.ProviderName),
		CldEnabled:     r.CldEnable != nil && *r.CldEnable,
		CodexEnabled:   r.CodexEnable != nil && *r.CodexEnable,
		Wires:          wires,
		PrimaryWire:    primary,
		AnthropicWire:  anthropicWire,
		ChatWire:       chatWire,
		ResponsesWire:  responsesWire,
		Auth:           auth,
		WireAuth:       wireAuth,
		DiscoveryProxy: strings.TrimSpace(r.DiscoveryProxy),
		ModelsInclude: r.ModelsInclude,
		LegacyExclude: r.PIExclude,
		UsageEnabled:  usageEnabled,
		UsageAdapter:  firstNonEmpty(strings.TrimSpace(r.UsageAdapter), pt.Usage.Adapter),
		UsageMethod:   strings.ToUpper(firstNonEmpty(strings.TrimSpace(r.UsageMethod), pt.Usage.Method)),
		UsageURL:      usageURL,
		UsageAuth:     firstNonEmpty(strings.TrimSpace(r.UsageAuth), pt.Usage.Auth),
		UsageProxy:    strings.TrimSpace(r.UsageProxy),
		UsageTokenCmd: strings.TrimSpace(r.UsageTokenCmd),
		UsageSpec:     pt.Usage,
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
