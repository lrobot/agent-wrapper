package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The expected strings below were produced by the original jq implementation
// (~/.gemini/antigravity-cli/statusline.sh) with the same inputs, then frozen
// here. If a change to the layout is intentional, regenerate them from the
// reference script before updating this table.
func TestRenderStatusLineParity(t *testing.T) {
	cases := []struct {
		name  string
		input string
		out   string
	}{
		{
			name:  "01",
			input: `{"terminal_width":120,"conversation_title":"refactor the deployment pipeline","session_id":"9f2a1b3c4d5e","mode":"auto","model":{"display_name":"Gemini 4 Hydrogen (Medium)","id":"gemini-4-hydrogen"},"context_window":{"used_percentage":42.4},"email":"lrobot.qq@gmail.com","plan_tier":"Google AI Pro Quota","quota":{"5h":{"remaining_fraction":0.731,"reset_in_seconds":9000},"weekly":{"remaining_fraction":0.44,"reset_in_seconds":190000}}}`,
			out:   "lr*qq (Pro),[refactor the deployment pipel…],ctx:42%,5h:73%(2h30m),wk:44%(2d4h)                   auto:Hydrogen (Medium)",
		},
		{
			name:  "05",
			input: `{"terminal_width":100,"conversation_title":"重构高校数据同步流水线并验证","session_id":"abc","mode":"auto","model":{"display_name":"Gemini 4 Hydrogen (Medium)"},"context_window":{"used_percentage":88.6},"email":"luoyingh@gmail.com","plan_tier":"Antigravity Pro Quota","quota":{"5h":{"remaining_fraction":0.05,"reset_in_seconds":300},"weekly":{"remaining_fraction":0.999,"reset_in_seconds":86400}}}`,
			out:   "lu*gh (Pro),[重构高校数据同步流水线并验证],ctx:89%,5h:5%(5m),wk:100%(1d0h)    auto:Hydrogen (Medium)",
		},
		{
			name:  "06",
			input: `{}`,
			out:   "[untitled],ctx:0%                                                                    default:unknown",
		},
		{
			name:  "07",
			input: `{"terminal_width":0,"session_id":"deadbeefcafe1234","mode":"manual","model":{"id":"gemini-4-hydrogen"},"context_window":{"used_percentage":0},"email":"ab@x.com","plan_tier":""}`,
			out:   "ab,[deadbeef],ctx:0%                                                        manual:gemini-4-hydrogen",
		},
		{
			// Two windows tie on remaining fraction: the first one in document
			// order must win, exactly like jq's min_by.
			name:  "11",
			input: `{"terminal_width":110,"conversation_title":"quota tie","mode":"auto","model":{"display_name":"Gemini 4 Hydrogen"},"context_window":{"used_percentage":5},"email":"lrobotbw@gmail.com","plan_tier":"Google AI Pro","quota":{"5h":{"remaining_fraction":0.5,"reset_in_seconds":60},"5h-b":{"remaining_fraction":0.5,"reset_in_seconds":7200}}}`,
			out:   "lr*bw (Pro),[quota tie],ctx:5%,5h:50%(1m)                                                        auto:Hydrogen",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("COLUMNS", "100")
			var in statusLineInput
			if err := json.Unmarshal([]byte(tc.input), &in); err != nil {
				t.Fatalf("fixture is not valid JSON: %v", err)
			}
			got := renderStatusLine(&in, effectiveCols(in.TerminalWidth))
			if got != tc.out {
				t.Fatalf("mismatch\n got: %q\nwant: %q", got, tc.out)
			}
		})
	}
}

func TestEffectiveCols(t *testing.T) {
	width := 133.0
	if got := effectiveCols(&width); got != 133 {
		t.Fatalf("terminal_width should win, got %d", got)
	}
	zero := 0.0
	t.Setenv("COLUMNS", "95")
	if got := effectiveCols(&zero); got != 95 {
		t.Fatalf("COLUMNS fallback, got %d", got)
	}
	t.Setenv("COLUMNS", "")
	if got := effectiveCols(nil); got != fallbackCols {
		t.Fatalf("default fallback, got %d", got)
	}
}

func TestDisplayWidth(t *testing.T) {
	cases := map[string]int{
		"abc":     3,
		"中文":      4,
		"a中b":     4,
		"":        0,
		"e\u0301": 1, // combining acute renders inside the previous cell
		"⚠":       1,
		"🚀":       2, // outside the table above, counted as one cell
		"你好world": 9,
	}
	for input, want := range cases {
		if got := displayWidth(input); got != want {
			t.Fatalf("displayWidth(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestTruncateWidth(t *testing.T) {
	if got := truncateWidth("abcdef", 4); got != "abc…" {
		t.Fatalf("got %q", got)
	}
	// Wide characters count as two columns, so only one fits before the cut.
	if got := truncateWidth("中文中文", 4); got != "中…" {
		t.Fatalf("got %q", got)
	}
	if got := truncateWidth("abc", 10); got != "abc" {
		t.Fatalf("short strings are untouched, got %q", got)
	}
}

func TestMaskString(t *testing.T) {
	cases := map[string]string{
		"ab":        "ab",
		"abc":       "a*c",
		"abcd":      "a*d",
		"lrobot.qq": "lr*qq",
		"luoyingh":  "lu*gh",
		"a":         "a",
	}
	for input, want := range cases {
		if got := maskString(input); got != want {
			t.Fatalf("maskString(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestFormatSeconds(t *testing.T) {
	cases := map[float64]string{
		59:     "0m",
		300:    "5m",
		3600:   "1h0m",
		9000:   "2h30m",
		86400:  "1d0h",
		190000: "2d4h",
	}
	for seconds, want := range cases {
		value := seconds
		if got := formatSeconds(&value); got != want {
			t.Fatalf("formatSeconds(%v) = %q, want %q", seconds, got, want)
		}
	}
	if got := formatSeconds(nil); got != "" {
		t.Fatalf("nil should render empty, got %q", got)
	}
	zero := 0.0
	if got := formatSeconds(&zero); got != "" {
		t.Fatalf("zero should render empty, got %q", got)
	}
}

func TestLayoutNarrowTerminal(t *testing.T) {
	// Left plus right cannot share a line: the two halves are comma-joined.
	got := layoutStatusLine("abc", 3, "mode:model", 10, 8)
	if got != "abc,mode:model" {
		t.Fatalf("got %q", got)
	}
	// No left side at all: only the right half is printed.
	if got := layoutStatusLine("", 0, "mode:model", 10, 80); got != "mode:model" {
		t.Fatalf("got %q", got)
	}
	// Exactly two spare columns still pad rather than fall back to a comma.
	got = layoutStatusLine("ab", 2, "cd", 2, 6)
	if got != "ab  cd" {
		t.Fatalf("got %q", got)
	}
}

func TestAccountLabel(t *testing.T) {
	cases := []struct{ email, tier, want string }{
		{"lrobot.qq@gmail.com", "Google AI Pro Quota", "lr*qq (Pro)"},
		{"luoyingh@gmail.com", "Antigravity Ultra", "lu*gh (Ultra)"},
		{"ab@x.com", "", "ab"},
		{"", "Google AI Pro", "Pro"},
		{"", "", ""},
		{"abcd@x.com", "Google AI", "a*d"},
	}
	for _, tc := range cases {
		if got := accountLabel(tc.email, tc.tier); got != tc.want {
			t.Fatalf("accountLabel(%q,%q) = %q, want %q", tc.email, tc.tier, got, tc.want)
		}
	}
}

func TestStatusTitle(t *testing.T) {
	if got := statusTitle(&statusLineInput{ConversationTitle: "t", SessionID: "abcdefghi"}); got != "t" {
		t.Fatalf("title wins, got %q", got)
	}
	if got := statusTitle(&statusLineInput{SessionID: "abcdefghij"}); got != "abcdefgh" {
		t.Fatalf("session id must be cut to 8 runes, got %q", got)
	}
	if got := statusTitle(&statusLineInput{}); got != "untitled" {
		t.Fatalf("got %q", got)
	}
}

func TestQuotaDisabledAndMissingFraction(t *testing.T) {
	raw := `{"quota":{"5h":{"disabled":true,"remaining_fraction":0.1},"5h-alt":{"remaining_fraction":null},"weekly":{"remaining_fraction":0.25}}}`
	var in statusLineInput
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := formatQuota(&in.Quota, re5h, "5h"); got != "" {
		t.Fatalf("disabled and null windows must be skipped, got %q", got)
	}
	if got := formatQuota(&in.Quota, reWeekly, "wk"); got != "wk:25%" {
		t.Fatalf("got %q", got)
	}
}

func TestQuotaEmptyOrNull(t *testing.T) {
	for _, raw := range []string{`{}`, `{"quota":null}`, `{"quota":{}}`} {
		var in statusLineInput
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if got := formatQuota(&in.Quota, re5h, "5h"); got != "" {
			t.Fatalf("%s: got %q", raw, got)
		}
	}
}

func TestModelPrefixStripping(t *testing.T) {
	var in statusLineInput
	if err := json.Unmarshal([]byte(`{"model":{"display_name":"Gemini 4 Hydrogen (Medium)"}}`), &in); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := renderStatusLine(&in, 80)
	if !strings.HasSuffix(got, "default:Hydrogen (Medium)") {
		t.Fatalf("got %q", got)
	}
}

// Windows tooling often writes a UTF-8 BOM; the renderer must ignore it.
func TestRunStatusLineToleratesBOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "with-bom.json")
	body := []byte(`{"terminal_width":80,"email":"abcd@x.com"}`)
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, body...), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	oldStdin := os.Stdin
	t.Cleanup(func() { os.Stdin = oldStdin })
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	os.Stdin = file

	out := captureStdout(t, func() { runStatusLine() })
	if strings.Contains(out, statusUnavail) {
		t.Fatalf("BOM was not tolerated: %q", out)
	}
	if !strings.Contains(out, "a*d") || !strings.Contains(out, "default:unknown") {
		t.Fatalf("unexpected render: %q", out)
	}
}

// captureStdout runs fn and returns everything it wrote to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = writer
	defer func() { os.Stdout = old }()

	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(reader)
		done <- buf.String()
	}()

	fn()
	_ = writer.Close()
	return <-done
}
