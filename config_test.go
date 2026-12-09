package main

import (
	"strings"
	"testing"
)

// The type table below mirrors ai-info's provider-types.toml closely enough to
// pin the derivation rules. Every expectation was read from the live TS
// implementation so a drift shows up as a failure here.
func testTypes(t *testing.T) *ProviderTypes {
	t.Helper()
	doc, err := normalizeProviderTypes(rawProviderTypes{
		Version: 3,
		ProviderTypes: map[string]rawProviderType{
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

func TestResolveInstanceRequiresAnthropicWire(t *testing.T) {
	types := testTypes(t)
	_, err := resolveInstance("x", rawInstance{
		Type:          "anthropic-mirror",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Wires:         []string{"chat"},
	}, types)
	if err == nil {
		t.Fatal("expected an error when anthropic is disabled")
	}
	if got := err.Error(); !contains(got, "requires the anthropic wire") {
		t.Errorf("unexpected error: %v", got)
	}
}

func TestResolveInstanceDefaultsToTypeWires(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("gz", rawInstance{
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
	inst, err := resolveInstance("gz", rawInstance{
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
	inst, err := resolveInstance("x", rawInstance{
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
	inst, err := resolveInstance("x", rawInstance{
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
	if _, err := resolveInstance("x", rawInstance{Type: "nope", BaseURL: "https://a", SecretKeyName: "s"}, types); err == nil {
		t.Error("expected unknown type error")
	}
	_, err := resolveInstance("x", rawInstance{
		Type: "anthropic-mirror", BaseURL: "https://a", SecretKeyName: "s", Wires: []string{"responses"},
	}, types)
	if err == nil || !contains(err.Error(), "not supported") {
		t.Errorf("expected unsupported wire error, got %v", err)
	}
}

func TestInProfile(t *testing.T) {
	cases := []struct {
		profiles []string
		active   string
		want     bool
	}{
		{[]string{"default"}, "default", true},
		{[]string{"default"}, "work", false},
		{[]string{"*"}, "anything", true},
		{[]string{}, "default", false},
	}
	for _, c := range cases {
		inst := &Instance{Profiles: c.profiles}
		if got := inst.InProfile(c.active); got != c.want {
			t.Errorf("profiles=%v active=%q got %v want %v", c.profiles, c.active, got, c.want)
		}
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestAuthOverridePerInstance(t *testing.T) {
	types := testTypes(t)
	inst, err := resolveInstance("kimt", rawInstance{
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
	inst, err := resolveInstance("x", rawInstance{
		Type:          "openrouter",
		BaseURL:       "https://a.example",
		SecretKeyName: "s",
		Wires:         []string{"anthropic"},
		Override:      map[string]rawOverride{"anthropic": {Auth: "bearer", BaseURL: "https://b.example"}},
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
	_, err := resolveInstance("x", rawInstance{
		Type: "openrouter", BaseURL: "https://a.example", SecretKeyName: "s",
		Wires: []string{"anthropic"}, Auth: "basic",
	}, types)
	if err == nil {
		t.Fatal("expected invalid auth error")
	}
}

func TestApplyContextWindow(t *testing.T) {
	cases := []struct {
		id      string
		window  int64
		wantID  string
		wantEnv string
	}{
		// A 1M window becomes the client-side [1m] selector.
		{"deepseek-v4", 1048576, "deepseek-v4[1m]", ""},
		// Already tagged: no double suffix.
		{"deepseek-v4[1m]", 1048576, "deepseek-v4[1m]", ""},
		// Sub-1M custom id gets the explicit override.
		{"qwen-3.7-plus", 262144, "qwen-3.7-plus", "262144"},
		// A claude id claude already knows needs neither.
		{"claude-sonnet-5", 200000, "claude-sonnet-5", ""},
		// Unknown window: leave the id and clear any stale value.
		{"mystery", 0, "mystery", ""},
	}
	for _, c := range cases {
		env := map[string]*string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": strPtr("999")}
		gotID := applyContextWindow(c.id, c.window, env)
		if gotID != c.wantID {
			t.Errorf("id %q window %d: got %q want %q", c.id, c.window, gotID, c.wantID)
		}
		got := ""
		if p := env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"]; p != nil {
			got = *p
		}
		if got != c.wantEnv {
			t.Errorf("id %q window %d: env %q want %q", c.id, c.window, got, c.wantEnv)
		}
	}
}
