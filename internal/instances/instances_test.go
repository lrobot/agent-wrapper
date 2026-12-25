package instances

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The type table below mirrors ai-info's provider-types.toml closely enough to
// pin the derivation rules. Every expectation was read from the live TS
// implementation so a drift shows up as a failure here.
func testTypes(t *testing.T) *ProviderTypes {
	t.Helper()
	doc, err := NormalizeProviderTypes(RawProviderTypes{
		Version: 3,
		ProviderTypes: map[string]RawProviderType{
			"openrouter": {
				Chat:           "{base}/v1",
				Responses:      "{base}/v1",
				Anthropic:      "{base}{anthropic_base}",
				Models:         "{base}/v1/models",
				SupportedWires: []string{"anthropic", "chat", "responses"},
			},
			"newapi": {
				Chat:           "{base}",
				Responses:      "{base}/v1",
				Anthropic:      "{base}",
				Models:         "{base}/v1/models",
				SupportedWires: []string{"anthropic", "chat", "responses"},
			},
			"tm": {
				Chat:           "{base}/api/v3",
				Responses:      "{base}/api/v3",
				Anthropic:      "{base}/api/anthropic",
				Models:         "{base}/api/v3/models",
				SupportedWires: []string{"anthropic", "chat", "responses"},
				DefaultWires:   []string{"anthropic", "chat", "responses"},
			},
			"anthropic-mirror": {
				Anthropic:      "{base}/anthropic",
				Chat:           "{base}/anthropic",
				Models:         "{base}/v1/models",
				SupportedWires: []string{"anthropic", "chat"},
			},
			"bearer-mirror": {
				Anthropic:      "{base}/anthropic",
				Chat:           "{base}/anthropic",
				SupportedWires: []string{"anthropic", "chat"},
				Auth:           map[string]string{"anthropic": "bearer"},
			},
		},
	})
	if err != nil {
		t.Fatalf("normalizeProviderTypes: %v", err)
	}
	return doc
}

func TestDeriveAnthropicBase(t *testing.T) {
	pt := testTypes(t).Types["openrouter"]
	cases := []struct {
		name, base, anthBase, want string
	}{
		{"root", "https://globalai.vip", "", "https://globalai.vip"},
		{"prefixed", "https://token-plan-cn.xiaomimimo.com", "/anthropic", "https://token-plan-cn.xiaomimimo.com/anthropic"},
		{"trailing slash", "https://a.example/", "", "https://a.example"},
	}
	for _, c := range cases {
		got := derive(pt.WireTemplates[WireAnthropic], c.base, c.anthBase)
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestDeriveModelsURL(t *testing.T) {
	pt := testTypes(t).Types["tm"]
	got := derive(pt.ModelsTemplate, "https://token.gzlangze.cn", "")
	if want := "https://token.gzlangze.cn/api/v3/models"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestCollapseSlashesKeepsScheme(t *testing.T) {
	cases := map[string]string{
		"https://a.example//v1":    "https://a.example/v1",
		"https://a.example///x":    "https://a.example/x",
		"https://a.example/v1":     "https://a.example/v1",
		"https://a.example":        "https://a.example",
		"http://a.example/api//v3": "http://a.example/api/v3",
	}
	for in, want := range cases {
		if got := collapseSlashes(in); got != want {
			t.Errorf("collapseSlashes(%q) = %q want %q", in, got, want)
		}
	}
}

func TestDeriveWithEmptyAnthropicBaseDoesNotDoubleSlash(t *testing.T) {
	// A template like "{base}{anthropic_base}/x" with an empty prefix would
	// otherwise produce "https://h/x" only if slashes collapse correctly.
	got := derive("{base}{anthropic_base}/v1/messages", "https://h.example", "")
	if want := "https://h.example/v1/messages"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// A wire neither launcher can speak (chat only) is unusable: cld needs anthropic,
// cdx needs responses.
func TestResolveInstanceRequiresAUsableWire(t *testing.T) {
	types := testTypes(t)
	_, err := resolveInstance("x", RawInstance{
		Type:          "anthropic-mirror",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Wires:         []string{"chat"},
	}, types)
	if err == nil {
		t.Fatal("expected an error when neither anthropic nor responses is enabled")
	}
	if got := err.Error(); !contains(got, "anthropic wire") || !contains(got, "responses wire") {
		t.Errorf("unexpected error: %v", got)
	}
}

// A responses-only instance is valid for cdx and must resolve without an
// anthropic endpoint.
func TestResolveInstanceAcceptsResponsesOnly(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("x", RawInstance{
		Type:          "tm",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Wires:         []string{"responses"},
	}, types)
	if err != nil {
		t.Fatalf("responses-only instance should resolve: %v", err)
	}
	if inst.AnthropicWire != "" {
		t.Errorf("AnthropicWire = %q, want empty", inst.AnthropicWire)
	}
	if inst.ResponsesWire != "https://a.example/api/v3" {
		t.Errorf("ResponsesWire = %q, want https://a.example/api/v3", inst.ResponsesWire)
	}
}

func TestResolveInstanceDefaultsToTypeWires(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("gz", RawInstance{
		Type:          "tm",
		BaseURL:       "https://token.gzlangze.cn",
		SecretKeyName: "gzlangze",
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	if len(inst.Wires) != 3 {
		t.Errorf("want 3 default wires, got %v", inst.Wires)
	}
	if inst.AnthropicWire != "https://token.gzlangze.cn/api/anthropic" {
		t.Errorf("anthropic endpoint: %q", inst.AnthropicWire)
	}
	if inst.ModelsURL != "https://token.gzlangze.cn/api/v3/models" {
		t.Errorf("models url: %q", inst.ModelsURL)
	}
}

func TestModelCatalogDoesNotRenameWireID(t *testing.T) {
	types := testTypes(t)
	visible := true
	inst, err := resolveInstance("gz", RawInstance{
		Type:          "tm",
		BaseURL:       "https://token.gzlangze.cn",
		SecretKeyName: "gzlangze",
		Models: map[string]rawModel{
			"cmcc-dsv41017-free": {ModelCatalog: "deepseek/deepseek-v4.1-flash", Visible: &visible},
		},
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	if len(inst.ModelRules) != 1 {
		t.Fatalf("want 1 model rule, got %d", len(inst.ModelRules))
	}
	rule := inst.ModelRules[0]
	if rule.ID != "cmcc-dsv41017-free" {
		t.Errorf("wire id changed: %q", rule.ID)
	}
	if rule.CatalogID != "deepseek/deepseek-v4.1-flash" {
		t.Errorf("catalog id: %q", rule.CatalogID)
	}
}

func TestReasoningAndImageOverrides(t *testing.T) {
	types := testTypes(t)
	no := false
	yes := true
	ctx := int64(200000)
	inst, err := resolveInstance("x", RawInstance{
		Type:          "tm",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Models: map[string]rawModel{
			"m": {ImageInput: &no, Reasoning: &yes, ContextWindow: &ctx},
		},
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	rule := inst.ModelRules[0]
	if rule.ImageInput == nil || *rule.ImageInput {
		t.Error("image_input override lost")
	}
	if rule.Reasoning == nil || !*rule.Reasoning {
		t.Error("reasoning override lost")
	}
	if rule.ContextWindow == nil || *rule.ContextWindow != ctx {
		t.Error("context_window override lost")
	}
}

func TestBearerAuthFromType(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("x", RawInstance{
		Type:          "bearer-mirror",
		BaseURL:       "https://api.kimi.com/coding",
		SecretKeyName: "s",
		Wires:         []string{"anthropic"},
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	if inst.Auth != "bearer" {
		t.Errorf("auth = %q want bearer", inst.Auth)
	}
}

func TestUnknownTypeAndUnsupportedWire(t *testing.T) {
	types := testTypes(t)
	if _, err := resolveInstance("x", RawInstance{Type: "nope", BaseURL: "https://a", SecretKeyName: "s"}, types); err == nil {
		t.Error("expected unknown type error")
	}
	_, err := resolveInstance("x", RawInstance{
		Type: "anthropic-mirror", BaseURL: "https://a", SecretKeyName: "s", Wires: []string{"responses"},
	}, types)
	if err == nil || !contains(err.Error(), "not supported") {
		t.Errorf("expected unsupported wire error, got %v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// cldEnum is the gate cld applies; repeated here so the resolution tests can
// exercise the opt-in path without importing cmd/cld.
func cldEnum(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func TestAuthOverridePerInstance(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("kimt", RawInstance{
		Type:          "openrouter",
		BaseURL:       "https://api.kimi.com/coding",
		SecretKeyName: "kimitoken",
		Wires:         []string{"anthropic"},
		Auth:          "bearer",
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	if inst.Auth != "bearer" {
		t.Errorf("auth = %q want bearer", inst.Auth)
	}
}

func TestAuthOverrideHiddenInTable(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("x", RawInstance{
		Type:          "openrouter",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Wires:         []string{"anthropic"},
		Override:      map[string]RawOverride{"anthropic": {Auth: "bearer", BaseURL: "https://b.example"}},
	}, types)
	if err != nil {
		t.Fatalf("resolveInstance: %v", err)
	}
	if inst.Auth != "bearer" {
		t.Errorf("auth = %q want bearer", inst.Auth)
	}
	if inst.AnthropicWire != "https://b.example" {
		t.Errorf("anthropic wire = %q", inst.AnthropicWire)
	}
}

func TestInvalidAuthRejected(t *testing.T) {
	types := testTypes(t)
	_, err := resolveInstance("x", RawInstance{
		Type: "openrouter", BaseURL: "https://a.example", SecretKeyName: "s",
		Wires: []string{"anthropic"}, Auth: "basic",
	}, types)
	if err == nil {
		t.Fatal("expected invalid auth error")
	}
}

// [defaults] is opt-in per key: an absent key must not enable a permission gate,
// and the two flags stay independent because cdx's also drops the sandbox.
func TestDefaultsOptIn(t *testing.T) {
	cases := []struct {
		name string
		body string
		want Defaults
	}{
		{"no defaults table", "", Defaults{}},
		{"empty table", "[defaults]\n", Defaults{}},
		{"cld only", "[defaults]\ncld_skip_permissions = true\n",
			Defaults{CldSkipPermissions: true}},
		{"cdx only", "[defaults]\ncdx_bypass_approvals = true\n",
			Defaults{CdxBypassApprovals: true}},
		{"both", "[defaults]\ncld_skip_permissions = true\ncdx_bypass_approvals = true\n",
			Defaults{CldSkipPermissions: true, CdxBypassApprovals: true}},
		{"explicit false", "[defaults]\ncld_skip_permissions = false\ncdx_bypass_approvals = false\n",
			Defaults{}},
	}
	for _, c := range cases {
		p := filepath.Join(t.TempDir(), "instances.toml")
		body := "version = 3\n" + c.body + "\n[instances.x]\ntype = \"tm\"\nbase_url = \"https://a.test\"\nsecret_key_name = \"s\"\ncld_enable = true\nwires = [ \"anthropic\" ]\n"
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_INSTANCES_CONFIG", p)

		set, err := LoadInstances(testTypes(t), func(r RawInstance) bool { return r.CldEnable != nil && *r.CldEnable })
		if err != nil {
			t.Fatalf("%s: LoadInstances: %v", c.name, err)
		}
		if set.Defaults != c.want {
			t.Errorf("%s: Defaults = %+v, want %+v", c.name, set.Defaults, c.want)
		}
	}
}

func TestLoadAllInstancesChatOnlyAndWireAuth(t *testing.T) {
	types, err := NormalizeProviderTypes(RawProviderTypes{
		Version: 3,
		ProviderTypes: map[string]RawProviderType{
			"chat_only": {
				Chat:           "{base}",
				Models:         "{base}/models",
				SupportedWires: []string{"chat"},
				DefaultWires:   []string{"chat"},
			},
			"multi": {
				Anthropic:      "{base}/api/anthropic",
				Chat:           "{base}/api/v3",
				Responses:      "{base}/api/v3",
				Models:         "{base}/api/v3/models",
				SupportedWires: []string{"anthropic", "chat", "responses"},
				DefaultWires:   []string{"anthropic", "chat", "responses"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NormalizeProviderTypes: %v", err)
	}

	p := filepath.Join(t.TempDir(), "instances.toml")
	body := `version = 3

[instances.chat_inst]
type = "chat_only"
base_url = "https://chat.example.test/v1"
secret_key_name = "chat_key"
discovery_proxy = "socks5://127.0.0.1:7890"

[instances.multi_inst]
type = "multi"
base_url = "https://multi.example.test"
secret_key_name = "multi_key"
auth = "x-api-key"

[instances.multi_inst.override.chat]
auth = "bearer"
base_url = "https://override.example.test/v1"
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_INSTANCES_CONFIG", p)

	set, err := LoadAllInstances(types)
	if err != nil {
		t.Fatalf("LoadAllInstances: %v", err)
	}
	if len(set.Broken) != 0 {
		t.Fatalf("unexpected broken instances: %+v", set.Broken)
	}

	chatInst := set.Enabled["chat_inst"]
	if chatInst == nil {
		t.Fatal("chat_inst missing")
	}
	if chatInst.ChatWire != "https://chat.example.test/v1" {
		t.Errorf("chatInst.ChatWire = %q", chatInst.ChatWire)
	}
	if chatInst.WireAuth[WireChat] != "bearer" {
		t.Errorf("chatInst.WireAuth[chat] = %q, want bearer", chatInst.WireAuth[WireChat])
	}
	if chatInst.DiscoveryProxy != "socks5://127.0.0.1:7890" {
		t.Errorf("chatInst.DiscoveryProxy = %q", chatInst.DiscoveryProxy)
	}

	multi := set.Enabled["multi_inst"]
	if multi == nil {
		t.Fatal("multi_inst missing")
	}
	if multi.ChatWire != "https://override.example.test/v1" {
		t.Errorf("multi.ChatWire = %q", multi.ChatWire)
	}
	if multi.WireAuth[WireAnthropic] != "x-api-key" {
		t.Errorf("multi.WireAuth[anthropic] = %q, want x-api-key", multi.WireAuth[WireAnthropic])
	}
	if multi.WireAuth[WireChat] != "bearer" {
		t.Errorf("multi.WireAuth[chat] = %q, want bearer", multi.WireAuth[WireChat])
	}
	if multi.WireAuth[WireResponses] != "bearer" {
		t.Errorf("multi.WireAuth[responses] = %q, want bearer", multi.WireAuth[WireResponses])
	}
}

func TestGlobalDisableSkipsValidationAndEveryLoader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "instances.toml")
	body := `version = 3

[instances.off_broken]
global_disable = true
type = "nonexistent_type"
base_url = ""
cld_enable = true
codex_enable = true
usage_enable = true

[instances.off_explicit_false]
global_disable = false
type = "tm"
base_url = "https://a.test"
secret_key_name = "s"
cld_enable = true
wires = [ "anthropic" ]
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_INSTANCES_CONFIG", p)

	types := testTypes(t)

	// LoadInstances (cld/cdx/agusage)
	set, err := LoadInstances(types, func(r RawInstance) bool { return r.CldEnable != nil && *r.CldEnable })
	if err != nil {
		t.Fatalf("LoadInstances: %v", err)
	}
	if _, ok := set.Enabled["off_broken"]; ok {
		t.Error("off_broken must not be enabled")
	}
	if len(set.Broken) != 0 {
		t.Errorf("off_broken must not be validated into Broken, got %+v", set.Broken)
	}
	if len(set.GlobalDisabled) != 1 || set.GlobalDisabled[0] != "off_broken" {
		t.Errorf("GlobalDisabled = %v, want [off_broken]", set.GlobalDisabled)
	}
	if _, ok := set.Enabled["off_explicit_false"]; !ok {
		t.Error("off_explicit_false should remain enabled when global_disable = false")
	}

	// LoadAllInstances (agent_server)
	all, err := LoadAllInstances(types)
	if err != nil {
		t.Fatalf("LoadAllInstances: %v", err)
	}
	if _, ok := all.Enabled["off_broken"]; ok {
		t.Error("off_broken must not be enabled in LoadAllInstances")
	}
	if len(all.Broken) != 0 {
		t.Errorf("off_broken must not be in Broken for LoadAllInstances, got %+v", all.Broken)
	}
	if len(all.GlobalDisabled) != 1 || all.GlobalDisabled[0] != "off_broken" {
		t.Errorf("all.GlobalDisabled = %v, want [off_broken]", all.GlobalDisabled)
	}
	if _, ok := all.Enabled["off_explicit_false"]; !ok {
		t.Error("off_explicit_false should remain enabled in LoadAllInstances")
	}
}
