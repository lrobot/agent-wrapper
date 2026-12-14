package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lrobot/cld/internal/instances"
)

// cld_enable is opt-in: absent must mean disabled, because the instance file is
// shared with Pi and an inherited default would hand the launcher gateways the
// operator never intended to expose. The gate lives in LoadInstances, ahead of
// any per-entry validation.
func TestCldEnableGate(t *testing.T) {
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"absent", "", false},
		{"explicit true", "cld_enable = true", true},
		{"explicit false", "cld_enable = false", false},
	}
	for _, c := range cases {
		body := "version = 3\n\n[instances.x]\ntype = \"tm\"\nbase_url = \"https://a.test\"\nsecret_key_name = \"s\"\nwires = [ \"anthropic\" ]\n" + c.line + "\n"
		writeInstances(t, body)

		set, err := instances.LoadInstances(googleOpenAITypes(t), cldVisible)
		if err != nil {
			t.Fatalf("%s: LoadInstances: %v", c.name, err)
		}
		_, enabled := set.Enabled["x"]
		if enabled != c.want {
			t.Errorf("%s: enabled = %v, want %v", c.name, enabled, c.want)
		}
		if !c.want && len(set.Broken) != 0 {
			t.Errorf("%s: Broken = %#v, want none", c.name, set.Broken)
		}
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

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

// oneUnusableInstance is a version-3 file where a chat-only provider sits next
// to a launchable anthropic one. Before the fix, the chat-only entry failed the
// whole load and nothing could be listed.
const oneUnusableInstance = `version = 3

[instances.chatonly]
type = "google-openai"
base_url = "https://generativelanguage.googleapis.com/v1beta/openai"
secret_key_name = "s1"
cld_enable = true
wires = [ "chat" ]

[instances.work]
type = "tm"
base_url = "https://example.test"
secret_key_name = "s2"
cld_enable = true
wires = [ "anthropic" ]

[instances.spare]
type = "tm"
base_url = "https://spare.test"
secret_key_name = "s3"
wires = [ "anthropic" ]
`

// googleOpenAITypes mirrors the real provider-types.toml entry: chat is the only
// supported wire, so a cld instance can never satisfy the anthropic requirement.
func googleOpenAITypes(t *testing.T) *instances.ProviderTypes {
	t.Helper()
	doc, err := instances.NormalizeProviderTypes(instances.RawProviderTypes{
		Version: 3,
		ProviderTypes: map[string]instances.RawProviderType{
			"google-openai": {
				Chat:           "{base}",
				Models:         "{base}/models",
				SupportedWires: []string{"chat"},
			},
			"tm": {
				Chat:           "{base}/api/v3",
				Anthropic:      "{base}/api/anthropic",
				SupportedWires: []string{"anthropic", "chat"},
			},
		},
	})
	if err != nil {
		t.Fatalf("normalizeProviderTypes: %v", err)
	}
	return doc
}

func writeInstances(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "instances.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_INSTANCES_CONFIG", p)
	pt := filepath.Join(dir, "provider-types.toml")
	ptBody := `version = 3

[provider_types.google-openai]
chat = "{base}"
models = "{base}/models"
supported_wires = ["chat"]

[provider_types.tm]
chat = "{base}/api/v3"
anthropic = "{base}/api/anthropic"
supported_wires = ["anthropic", "chat"]
`
	if err := os.WriteFile(pt, []byte(ptBody), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PROVIDER_TYPES", pt)
	return p
}

func TestLoadInstancesSkipsUnusableEntry(t *testing.T) {
	writeInstances(t, oneUnusableInstance)

	set, err := instances.LoadInstances(googleOpenAITypes(t), cldVisible)
	if err != nil {
		t.Fatalf("LoadInstances: %v", err)
	}
	if _, ok := set.Enabled["work"]; !ok {
		t.Error("the usable instance was dropped along with the bad one")
	}
	if _, ok := set.Enabled["chatonly"]; ok {
		t.Error("chat-only instance should not resolve")
	}
	if len(set.Broken) != 1 || set.Broken[0].Name != "chatonly" {
		t.Fatalf("Broken = %#v, want exactly chatonly", set.Broken)
	}
	if !strings.Contains(set.Broken[0].Reason, "anthropic wire") {
		t.Errorf("reason should name the anthropic requirement, got %q", set.Broken[0].Reason)
	}
}

// The cld_enable gate runs before validation: an instance that never opted in is
// neither resolved nor reported, even when its type could not serve cld at all.
func TestLoadInstancesIgnoresDisabledEvenWhenBroken(t *testing.T) {
	writeInstances(t, `version = 3

# Never opted in AND unusable: must stay completely invisible.
[instances.pi_only_junk]
type = "google-openai"
base_url = "https://junk.test"
secret_key_name = "s"
wires = [ "chat" ]

# Never opted in and perfectly usable: also invisible.
[instances.pi_only_fine]
type = "tm"
base_url = "https://fine.test"
secret_key_name = "s"
wires = [ "anthropic" ]
`)

	set, err := instances.LoadInstances(googleOpenAITypes(t), cldVisible)
	if err != nil {
		t.Fatalf("LoadInstances: %v", err)
	}
	if len(set.Enabled) != 0 {
		t.Errorf("Enabled = %#v, want none", set.Enabled)
	}
	if len(set.Broken) != 0 {
		t.Errorf("Broken = %#v, want none: a Pi-only entry must not be validated", set.Broken)
	}
	if len(set.Disabled) != 2 {
		t.Errorf("Disabled = %#v, want both names remembered", set.Disabled)
	}
}

func TestLoadInstancesOnlyKeepsEnabled(t *testing.T) {
	writeInstances(t, oneUnusableInstance)

	set, err := loadInstances()
	if err != nil {
		t.Fatalf("loadInstances: %v", err)
	}
	// "work" is enabled; "spare" omits cld_enable and must not be usable.
	if _, ok := set.Enabled["work"]; !ok {
		t.Error("enabled instance missing")
	}
	if _, ok := set.Enabled["spare"]; ok {
		t.Error("an instance without cld_enable must not be usable")
	}
	if len(set.Broken) != 1 || set.Broken[0].Name != "chatonly" {
		t.Errorf("Broken = %#v, want only chatonly", set.Broken)
	}
	if len(set.Disabled) != 1 || set.Disabled[0] != "spare" {
		t.Errorf("Disabled = %#v, want [spare]", set.Disabled)
	}
}

func TestUnavailableReasonDistinguishesAbsentFromDisabled(t *testing.T) {
	writeInstances(t, oneUnusableInstance)

	set, err := loadInstances()
	if err != nil {
		t.Fatalf("loadInstances: %v", err)
	}

	reason, configured := unavailableReason("spare", set)
	if !configured {
		t.Fatal("spare is in the file, so it must count as configured")
	}
	if !strings.Contains(reason, "cld_enable") {
		t.Errorf("reason = %q, want a cld_enable explanation", reason)
	}

	// A broken-but-opted-in instance reports the real reason instead.
	reason, configured = unavailableReason("chatonly", set)
	if !configured {
		t.Fatal("chatonly is in the file, so it must count as configured")
	}
	if !strings.Contains(reason, "anthropic wire") {
		t.Errorf("reason = %q, want the wire error", reason)
	}

	if _, configured := unavailableReason("nope", set); configured {
		t.Error("an unknown name must not look configured, or it would stop passing through to claude")
	}
}

// captureOutput redirects os.Stdout/os.Stderr for the duration of fn, so tests can
// assert on what a command printed without spawning a process.
func captureOutput(t *testing.T, fn func()) (string, string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origOut, origErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	defer func() { os.Stdout, os.Stderr = origOut, origErr }()

	fn()

	outW.Close()
	errW.Close()
	out, _ := io.ReadAll(outR)
	errOut, _ := io.ReadAll(errR)
	return string(out), string(errOut)
}

// `cld --list` prints enabled names on stdout and stays quiet about the ordinary
// "never opted in" entries, which are most of a file shared with Pi. Only real
// misconfiguration is worth a diagnostic.
func TestListInstancesPrintsEnabledOnStdoutOnly(t *testing.T) {
	writeInstances(t, oneUnusableInstance)

	stdout, stderr := captureOutput(t, func() {
		if err := listInstances(); err != nil {
			t.Fatalf("listInstances: %v", err)
		}
	})
	if strings.TrimSpace(stdout) != "work" {
		t.Errorf("stdout = %q, want just the enabled instance", stdout)
	}
	if !strings.Contains(stderr, "chatonly") {
		t.Errorf("stderr should report the broken instance, got %q", stderr)
	}
	if strings.Contains(stderr, "spare") {
		t.Errorf("an instance that never opted in must not be narrated, got %q", stderr)
	}
	if strings.Contains(stdout, "skipping") {
		t.Error("diagnostics leaked into stdout")
	}
}

// A file where nothing is enabled at all is a normal state, so --list must be
// completely silent rather than explaining 20 entries.
func TestListInstancesSilentWhenNothingEnabled(t *testing.T) {
	writeInstances(t, `version = 3

[instances.a]
type = "tm"
base_url = "https://a.test"
secret_key_name = "s"
wires = [ "anthropic" ]

[instances.b]
type = "tm"
base_url = "https://b.test"
secret_key_name = "s"
wires = [ "anthropic" ]
`)

	stdout, stderr := captureOutput(t, func() {
		if err := listInstances(); err != nil {
			t.Fatalf("listInstances: %v", err)
		}
	})
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty when instances simply opted out", stderr)
	}
}

// The skip-permissions flag is prepended only when [defaults] asks for it; the
// user's own arguments keep their order either way.
func TestBuildLaunchArgsSkipPermissionsGate(t *testing.T) {
	cases := []struct {
		name string
		skip bool
		user []string
		want []string
	}{
		{"off by default", false, nil, []string{}},
		{"off keeps user args", false, []string{"--resume"}, []string{"--resume"}},
		{"on prepends", true, nil, []string{"--dangerously-skip-permissions"}},
		{"on keeps user args after", true, []string{"--resume"}, []string{"--dangerously-skip-permissions", "--resume"}},
	}
	for _, c := range cases {
		got := buildLaunchArgs(c.skip, c.user)
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
