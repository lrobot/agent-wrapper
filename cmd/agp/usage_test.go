package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseUsageArgs(t *testing.T) {
	opts, err := parseUsageArgs([]string{"qq", "--json"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.account != "qq" || !opts.json {
		t.Fatalf("got %+v", opts)
	}

	opts, err = parseUsageArgs([]string{"--yaml", "--models"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.yaml || !opts.models || opts.account != "" {
		t.Fatalf("got %+v", opts)
	}

	if _, err := parseUsageArgs([]string{"--json", "--yaml"}); err == nil {
		t.Fatal("json+yaml must conflict")
	}
	if _, err := parseUsageArgs([]string{"a", "b"}); err == nil {
		t.Fatal("two account names must fail")
	}
	if _, err := parseUsageArgs([]string{"--nope"}); err == nil {
		t.Fatal("unknown flag must fail")
	}
	if _, err := parseUsageArgs([]string{"--help"}); err != errUsageHelp {
		t.Fatalf("expected the help sentinel, got %v", err)
	}
}

func TestQuotaGroups(t *testing.T) {
	summary := map[string]any{
		"groups": []any{
			map[string]any{
				"displayName": "Gemini Models",
				"description": "Models within this group: A, B",
				"buckets": []any{
					map[string]any{
						"bucketId":          "gemini-weekly",
						"displayName":       "Weekly Limit Remaining",
						"window":            "weekly",
						"remainingFraction": 0.6872045,
						"resetTime":         "2099-01-01T00:00:00Z",
					},
					map[string]any{
						// no fraction and no id: must be dropped
						"description": "noise",
					},
					map[string]any{
						// fraction clamped above 1
						"bucketId":          "gemini-5h",
						"remainingFraction": 1.7,
					},
				},
			},
			map[string]any{
				// group without buckets or description: dropped
				"displayName": "Empty",
			},
		},
	}

	groups := quotaGroups(summary)
	if len(groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(groups))
	}
	group := groups[0]
	if group.Name != "Gemini Models" || !strings.Contains(group.Description, "Models within") {
		t.Fatalf("unexpected group: %+v", group)
	}
	if len(group.Buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(group.Buckets))
	}
	weekly := group.Buckets[0]
	if weekly.ID != "gemini-weekly" || weekly.RemainingPercent != 68.7 {
		t.Fatalf("unexpected bucket: %+v", weekly)
	}
	if weekly.ResetIn == "" || weekly.ResetInSeconds <= 0 {
		t.Fatalf("reset info missing: %+v", weekly)
	}
	if group.Buckets[1].RemainingFraction != 1 {
		t.Fatalf("fraction must be clamped to 1, got %v", group.Buckets[1].RemainingFraction)
	}
}

func TestPlanLabelPrefersPaidTier(t *testing.T) {
	assist := map[string]any{
		"currentTier": map[string]any{"name": "Free", "id": "free-tier"},
		"paidTier":    map[string]any{"name": "Google AI Pro", "id": "g1-pro-tier"},
	}
	if got := planLabel(assist); got != "Google AI Pro (g1-pro-tier)" {
		t.Fatalf("got %q", got)
	}
	if got := planLabel(map[string]any{"currentTier": map[string]any{"id": "free-tier"}}); got != "free-tier" {
		t.Fatalf("fallback to currentTier id, got %q", got)
	}
	if got := planLabel(map[string]any{}); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

func TestProjectID(t *testing.T) {
	cases := []map[string]any{
		{"antigravityProjectId": "a"},
		{"projectId": "b"},
		{"antigravityProjectId": "a", "projectId": "b"},
	}
	want := []string{"a", "b", "a"}
	for i, input := range cases {
		if got := projectID(input); got != want[i] {
			t.Fatalf("case %d: got %q want %q", i, got, want[i])
		}
	}
}

func TestPercentAndSpans(t *testing.T) {
	if got := percent(0.6872045); got != 68.7 {
		t.Fatalf("percent = %v", got)
	}
	if got := percent(1); got != 100 {
		t.Fatalf("percent = %v", got)
	}
	cases := map[int64]string{
		0:      "",
		59:     "0m",
		300:    "5m",
		3510:   "58m",
		3600:   "1h",
		5400:   "1.5h",
		23400:  "6.5h",
		90000:  "1d1h",
		190000: "2d4h",
		273600: "3d4h",
	}
	for seconds, want := range cases {
		if got := compactSpan(seconds); got != want {
			t.Fatalf("compactSpan(%d) = %q want %q", seconds, got, want)
		}
	}
	if _, readable := resetIn("2099-01-01T00:00:00Z"); readable == "" {
		t.Fatal("expected a readable reset span")
	}
	if seconds, readable := resetIn("2000-01-01T00:00:00Z"); seconds != 0 || readable != "now" {
		t.Fatalf("past timestamps render as now, got %d/%q", seconds, readable)
	}
	if _, readable := resetIn("garbage"); readable != "" {
		t.Fatalf("unparsable timestamps are empty, got %q", readable)
	}
}

func TestProgressBarAndFormatPercent(t *testing.T) {
	if got := progressBar(1); got != "[####################]" {
		t.Fatalf("got %q", got)
	}
	if got := progressBar(0.5); got != "[##########----------]" {
		t.Fatalf("got %q", got)
	}
	if got := progressBar(0); got != "[--------------------]" {
		t.Fatalf("got %q", got)
	}
	if got := formatPercent(100); got != "100%" {
		t.Fatalf("got %q", got)
	}
	if got := formatPercent(68.7); got != "68.7%" {
		t.Fatalf("got %q", got)
	}
}

// sampleReport is shared by the text and YAML snapshot tests.
func sampleReport() usageReport {
	return usageReport{
		Account:  "qq",
		Email:    "lrobot.qq@gmail.com",
		Plan:     "Google AI Pro (g1-pro-tier)",
		Project:  "proj-123",
		Endpoint: "https://daily-cloudcode-pa.googleapis.com",
		Fetched:  "2026-12-10T08:48:17+08:00",
		Groups: []usageGroup{{
			Name:        "Gemini Models",
			Description: "Models within this group: A",
			Buckets: []usageBucket{{
				ID:                "gemini-weekly",
				Name:              "Weekly Limit Remaining",
				Window:            "weekly",
				RemainingFraction: 0.6872045,
				RemainingPercent:  68.7,
				ResetTime:         "2026-12-14T02:19:18Z",
				ResetIn:           "4d1h",
				ResetInSeconds:    351058,
			}},
		}},
		Models: []usageModel{{
			ID:                "gemini-4-hydrogen",
			Name:              "Gemini 4 Hydrogen",
			RemainingFraction: 1,
			RemainingPercent:  100,
			ResetIn:           "5h",
			Recommended:       true,
			Thinking:          true,
		}},
		Errors: []usageNotice{{Scope: "quota_summary", Message: "needs a paid subscription"}},
	}
}

func TestFormatUsageText(t *testing.T) {
	got := formatUsageText(sampleReport())
	for _, want := range []string{
		"account  qq (lrobot.qq@gmail.com)",
		"plan     Google AI Pro (g1-pro-tier)",
		"project  proj-123",
		"Gemini Models",
		"[##############------] Weekly Limit Remaining: 68.7% (4d1h) left",
		"gemini-4-hydrogen",
		"100% (5h) left",
		"[recommended,thinking]",
		"warnings",
		"quota_summary: needs a paid subscription",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("text output is missing %q\n---\n%s", want, got)
		}
	}
}

func TestUsageYAMLIsValidAndStable(t *testing.T) {
	got := usageYAML(sampleReport())

	want := []string{
		"account: qq\n",
		`fetched_at: "2026-12-10T08:48:17+08:00"`,
		"groups:\n",
		"  - name: Gemini Models\n",
		"      - id: gemini-weekly\n",
		`        window: weekly`,
		"        remaining_percent: 68.7\n",
		`        reset_time: "2026-12-14T02:19:18Z"`,
		"models:\n",
		"    recommended: true\n",
		"errors:\n",
	}
	for _, fragment := range want {
		if !strings.Contains(got, fragment) {
			t.Fatalf("yaml output is missing %q\n---\n%s", fragment, got)
		}
	}
}

func TestUsageYAMLEmptyGroups(t *testing.T) {
	got := usageYAML(usageReport{Account: "(live)", Fetched: "2026-12-10T08:48:17+08:00"})
	if !strings.Contains(got, "groups: []") {
		t.Fatalf("empty groups must render as [], got:\n%s", got)
	}
	if strings.Contains(got, "models:") {
		t.Fatalf("models must be omitted when empty, got:\n%s", got)
	}
}

func TestYAMLQuoting(t *testing.T) {
	cases := map[string]string{
		"Gemini Models":   "Gemini Models",
		"5h":              `"5h"`,
		"3p-weekly":       `"3p-weekly"`,
		"true":            `"true"`,
		"":                `""`,
		"a: b":            `"a: b"`,
		`quote"inside`:    `"quote\"inside"`,
		"2026-12-14T02:1": `"2026-12-14T02:1"`,
	}
	for input, want := range cases {
		if got := yamlScalar(input); got != want {
			t.Fatalf("yamlScalar(%q) = %q want %q", input, got, want)
		}
	}
}

func TestParseUsageCredential(t *testing.T) {
	raw := []byte(`{"id_token_email":"a@x.com","token":{"access_token":"acc","refresh_token":"ref","expiry":"2030-01-01T00:00:00+08:00"},"extra":1}`)
	cred, err := parseUsageCredential("acct", raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cred.email != "a@x.com" || cred.access != "acc" || cred.refresh != "ref" {
		t.Fatalf("unexpected credential: %+v", cred)
	}
	if cred.expiry.Year() != 2030 {
		t.Fatalf("expiry not parsed: %v", cred.expiry)
	}
	// Unknown fields must survive for write-back.
	if _, ok := cred.raw["extra"]; !ok {
		t.Fatal("unknown fields were dropped")
	}

	if _, err := parseUsageCredential("acct", []byte("nope")); err == nil {
		t.Fatal("invalid JSON must fail")
	}
	if _, err := parseUsageCredential("acct", []byte(`{"token":{}}`)); err == nil {
		t.Fatal("missing access token must fail")
	}
	if _, err := parseUsageCredential("acct", []byte(`{"id_token_email":"x"}`)); err == nil {
		t.Fatal("missing token block must fail")
	}
}

func TestEnsureFreshSkipsValidToken(t *testing.T) {
	cred, err := parseUsageCredential("a", []byte(`{"token":{"access_token":"acc","refresh_token":"ref","expiry":"2099-01-01T00:00:00Z"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// A nil client is fine: no request should be made.
	if err := cred.ensureFresh(nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cred.dirty {
		t.Fatal("valid token must not be rewritten")
	}
}

func TestEnsureFreshWithoutRefreshToken(t *testing.T) {
	cred, err := parseUsageCredential("a", []byte(`{"token":{"access_token":"acc","expiry":"2000-01-01T00:00:00Z"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := cred.ensureFresh(nil); err == nil {
		t.Fatal("expired token without refresh token must fail with a hint")
	}
}

func TestEnsureFreshRefreshesAndTracksNewRefreshToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.PostForm.Get("grant_type") != "refresh_token" {
			t.Errorf("grant_type = %q", r.PostForm.Get("grant_type"))
		}
		if r.PostForm.Get("refresh_token") != "old-refresh" {
			t.Errorf("refresh_token = %q", r.PostForm.Get("refresh_token"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-access",
			"expires_in":    3600,
			"refresh_token": "new-refresh",
		})
	}))
	defer server.Close()

	original := usageTokenURL
	usageTokenURL = server.URL
	defer func() { usageTokenURL = original }()

	cred, err := parseUsageCredential("a", []byte(`{"id_token_email":"a@x.com","token":{"access_token":"old","refresh_token":"old-refresh","expiry":"2000-01-01T00:00:00Z"},"keep":"me"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := cred.ensureFresh(server.Client()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if cred.access != "new-access" || cred.tokenKey["refresh_token"] != "new-refresh" {
		t.Fatalf("credential not updated: %+v", cred.tokenKey)
	}
	if !cred.dirty {
		t.Fatal("refresh must mark the credential dirty")
	}
	if cred.expiry.Before(time.Now()) {
		t.Fatalf("expiry not advanced: %v", cred.expiry)
	}
	if _, ok := cred.tokenKey["expiry"].(string); !ok {
		t.Fatalf("expiry field must be written back as a string: %v", cred.tokenKey["expiry"])
	}
}

func TestUsageSourceSavePreservesUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "acct.token")
	if err := os.WriteFile(path, []byte(`{"id_token_email":"a@x.com","keep":"me","token":{"access_token":"a"}}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	source := usageSource{account: "acct", path: path}
	cred, err := source.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cred.tokenKey["access_token"] = "b"
	if err := source.save(cred.raw); err != nil {
		t.Fatalf("save: %v", err)
	}

	reloaded, err := source.load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.access != "b" {
		t.Fatalf("access token not persisted: %q", reloaded.access)
	}
	if _, ok := reloaded.raw["keep"]; !ok {
		t.Fatal("unknown fields were dropped on save")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 600", perm)
	}
}

func TestUsageProxySchemes(t *testing.T) {
	cases := map[string]string{
		"socks5h://host:7890": "socks5",
		"socks5://host:7890":  "socks5",
		"http://host:7890":    "http",
		"https://host:7890":   "https",
	}
	for raw, wantScheme := range cases {
		t.Setenv("AGY_PROXY", raw)
		t.Setenv("ALL_PROXY", "")
		req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
		proxy, err := usageProxy(req)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if proxy == nil || proxy.Scheme != wantScheme {
			t.Fatalf("%s: got %+v", raw, proxy)
		}
	}
	// An unparsable proxy must surface an error rather than silently going direct.
	t.Setenv("AGY_PROXY", "://bad")
	if _, err := usageProxy(nil); err == nil {
		t.Fatal("expected an error for an invalid proxy URL")
	}
}

func TestOAuthClientDecodes(t *testing.T) {
	id, secret := oauthClient()
	if id == "" || secret == "" {
		t.Fatal("embedded OAuth client failed to decode")
	}
	if !strings.Contains(id, ".apps.googleusercontent.com") {
		t.Fatalf("client id looks wrong: %q", id)
	}
	if len(secret) < 20 {
		t.Fatalf("client secret looks truncated: %d bytes", len(secret))
	}
}

func TestVaultAccountsSkipsHiddenAndNonTokens(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.token", "a.token", ".hidden.token", "notes.txt", ".live-before-switch.token"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.token"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	t.Setenv("AGP_VAULT", dir)
	got := vaultAccounts()
	want := []string{"a", "b"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestBucketColumnsAndCells(t *testing.T) {
	reports := []usageReport{
		{Account: "aron", Groups: []usageGroup{{Buckets: []usageBucket{
			{ID: "gemini-weekly", RemainingPercent: 24.8, ResetIn: "3d4h"},
			{ID: "gemini-5h", RemainingPercent: 100, ResetIn: "5h"},
		}}}},
		{Account: "bw", Groups: []usageGroup{{Buckets: []usageBucket{
			{ID: "gemini-weekly", RemainingPercent: 100},
		}}}},
	}

	columns := bucketColumns(reports)
	if strings.Join(columns, ",") != "gemini-weekly,gemini-5h" {
		t.Fatalf("columns = %v", columns)
	}
	if got := bucketCell(reports[0], "gemini-5h"); got != "100% (5h)" {
		t.Fatalf("cell = %q", got)
	}
	if got := bucketCell(reports[1], "gemini-5h"); got != "-" {
		t.Fatalf("missing window should render as -, got %q", got)
	}
}

func TestFormatUsageTable(t *testing.T) {
	all := usageAllReport{
		FetchedAt: "2026-12-10T09:06:48+08:00",
		Accounts: []usageReport{
			{
				Account: "aron",
				Plan:    "Google AI Pro (g1-pro-tier)",
				Groups: []usageGroup{{Buckets: []usageBucket{
					{ID: "gemini-weekly", RemainingPercent: 24.8, ResetIn: "3d4h"},
				}}},
			},
			{
				Account: "qq",
				Plan:    "Google AI Pro (g1-pro-tier)",
				Live:    true,
				Groups: []usageGroup{{Buckets: []usageBucket{
					{ID: "gemini-weekly", RemainingPercent: 68.7, ResetIn: "6.5h"},
				}}},
			},
			{
				Account: "hd",
				Plan:    "Antigravity Starter Quota (g1-plus-tier)",
				Errors:  []usageNotice{{Scope: "quota_summary", Message: "needs a paid subscription"}},
			},
		},
	}

	got := formatUsageTable(all)
	for _, want := range []string{
		"account",
		"live",
		"gemini-weekly",
		"plan",
		"24.8% (3d4h)",
		"68.7% (6.5h)",
		"Google AI Pro (g1-pro-tier)",
		"Antigravity Starter Quota (g1-plus-tier)",
		"(* = live credential)",
		"hd: quota_summary: needs a paid subscription",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("table is missing %q\n---\n%s", want, got)
		}
	}

	// The live account is the only row with an asterisk in the live column.
	rows := strings.Split(got, "\n")
	var starred []string
	for _, row := range rows {
		fields := strings.Fields(row)
		if len(fields) > 1 && fields[1] == "*" {
			starred = append(starred, fields[0])
		}
	}
	if len(starred) != 1 || starred[0] != "qq" {
		t.Fatalf("live marker wrong: %v", starred)
	}
}

func TestUsageAllYAML(t *testing.T) {
	all := usageAllReport{
		FetchedAt: "2026-12-10T09:06:48+08:00",
		Accounts: []usageReport{{
			Account: "qq",
			Email:   "lrobot.qq@gmail.com",
			Plan:    "Google AI Pro (g1-pro-tier)",
			Fetched: "2026-12-10T09:06:48+08:00",
			Live:    true,
			Groups:  []usageGroup{},
		}},
	}
	got := usageAllYAML(all)
	for _, want := range []string{
		"fetched_at: \"2026-12-10T09:06:48+08:00\"\n",
		"accounts:\n",
		"  - account: qq\n",
		"    email: \"lrobot.qq@gmail.com\"\n",
		"    live: true\n",
		"    groups: []\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("yaml is missing %q\n---\n%s", want, got)
		}
	}
}

func TestReportFailed(t *testing.T) {
	if !reportFailed(usageReport{Errors: []usageNotice{{Scope: "x", Message: "y"}}}) {
		t.Fatal("errors without data must count as failed")
	}
	if reportFailed(usageReport{Plan: "p", Errors: []usageNotice{{Scope: "x", Message: "y"}}}) {
		t.Fatal("partial success is not a failure")
	}
	if reportFailed(usageReport{Groups: []usageGroup{{Name: "g"}}}) {
		t.Fatal("groups present is not a failure")
	}
}
