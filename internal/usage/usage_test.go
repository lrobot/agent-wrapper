package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lrobot/cld/internal/instances"
)

func TestParseBigModel(t *testing.T) {
	now := time.Unix(1700000000, 0)
	raw := `{
		"data": {
			"level": "pro",
			"limits": [
				{"type": "TOKENS_LIMIT", "percentage": 75.5, "nextResetTime": 1700604800000},
				{"type": "TOKENS_LIMIT", "percentage": 12.3, "nextResetTime": 1700018000000}
			]
		}
	}`
	var item Item
	if err := parseBigModel([]byte(raw), now, &item); err != nil {
		t.Fatalf("parseBigModel: %v", err)
	}
	if item.Tier != "pro" {
		t.Errorf("tier = %q, want pro", item.Tier)
	}
	if len(item.Windows) != 2 {
		t.Fatalf("windows = %d, want 2", len(item.Windows))
	}
	if item.Windows[0].Window != "5h" || item.Windows[0].UsedPercent != 12.3 || item.Windows[0].RemainingPercent != 87.7 {
		t.Errorf("5h = %+v", item.Windows[0])
	}
	if item.Windows[1].Window != "7d" || item.Windows[1].UsedPercent != 75.5 {
		t.Errorf("7d = %+v", item.Windows[1])
	}
}

func TestParseKimi(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	raw := `{
		"user": {"membership": {"level": "allegro"}},
		"limits": [{"window": {"duration": 300}, "detail": {"limit": "100", "remaining": "80", "resetTime": "2026-12-14T15:00:00Z"}}],
		"usages": {
			"limit_7d": {"used_ratio": 0.25, "reset_time": "2026-12-20T00:00:00Z"},
			"limit_month_total": {"used_ratio": 0.40, "reset_time": "2027-01-01T00:00:00Z"},
			"limit_month_code": {"used_ratio": 0.10, "reset_time": "2027-01-01T00:00:00Z"}
		}
	}`
	var item Item
	if err := parseKimi([]byte(raw), now, &item); err != nil {
		t.Fatalf("parseKimi: %v", err)
	}
	if item.Tier != "allegro" || len(item.Windows) != 4 {
		t.Fatalf("got tier=%q windows=%d", item.Tier, len(item.Windows))
	}
	if item.Windows[0].Window != "5h" || item.Windows[0].UsedPercent != 20 {
		t.Errorf("5h = %+v", item.Windows[0])
	}
	if item.Windows[2].Window != "1m" || item.Windows[2].UsedPercent != 40 {
		t.Errorf("1m = %+v", item.Windows[2])
	}
	if item.Windows[3].Window != "1m_code" || item.Windows[3].UsedPercent != 10 {
		t.Errorf("1m_code = %+v", item.Windows[3])
	}
}

func TestParseClaudeOAuth(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	raw := `{
		"five_hour": {"utilization": 15.0, "resets_at": "2026-12-14T14:00:00Z"},
		"seven_day": {"utilization": 50.0, "resets_at": "2026-12-18T00:00:00Z"}
	}`
	var item Item
	if err := parseClaudeOAuth([]byte(raw), now, &item); err != nil {
		t.Fatalf("parseClaudeOAuth: %v", err)
	}
	if len(item.Windows) != 2 || item.Windows[0].RemainingPercent != 85 || item.Windows[1].RemainingPercent != 50 {
		t.Errorf("windows = %+v", item.Windows)
	}
}

func TestFetchTMWithServer(t *testing.T) {
	var gotAuth, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		if r.URL.Path != "/api/v3/user/balance" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"is_active": true, "balance": 12.34}`))
	}))
	defer srv.Close()

	inst := &instances.Instance{
		Name:          "gzlangze",
		TypeName:      "tm",
		BaseURL:       srv.URL,
		UsageEnabled:  true,
		UsageAdapter:  "tm",
		UsageTokenCmd: "echo secret-key",
	}
	item := FetchInstance(context.Background(), inst, time.Now())
	if item.Error != "" {
		t.Fatalf("unexpected error: %s", item.Error)
	}
	if gotAuth != "Bearer secret-key" || gotUA != "cc-switch/1.0" {
		t.Errorf("headers auth=%q ua=%q", gotAuth, gotUA)
	}
	if item.Balance == nil || item.Balance.Remaining != 12.34 || item.Balance.Unit != "USD" {
		t.Errorf("balance = %+v", item.Balance)
	}
	if item.IsValid == nil || !*item.IsValid {
		t.Errorf("is_valid = %v", item.IsValid)
	}
}

func TestParseAGPUsageJSONAndRender(t *testing.T) {
	raw := `{
		"fetched_at": "2026-12-14T10:00:00+08:00",
		"accounts": [{
			"account": "aron",
			"email": "user@example.com",
			"plan": "PRO",
			"groups": [{
				"name": "Claude",
				"buckets": [{
					"id": "claude",
					"window": "5h",
					"remaining_percent": 80,
					"reset_time": "2026-12-14T15:00:00+08:00",
					"reset_in": "5h0m",
					"reset_in_seconds": 18000
				}]
			}]
		}]
	}`
	items, err := parseAGPUsageJSON([]byte(raw))
	if err != nil {
		t.Fatalf("parseAGPUsageJSON: %v", err)
	}
	if len(items) != 1 || items[0].Source != "agp" || items[0].Windows[0].UsedPercent != 20 {
		t.Fatalf("items = %+v", items)
	}

	var buf bytes.Buffer
	rep := Report{FetchedAt: "2026-12-14T10:00:00+08:00", Items: items}
	if err := RenderJSON(&buf, rep); err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("decode rendered JSON: %v", err)
	}
	if len(decoded.Items) != 1 || decoded.Items[0].Name != "aron" {
		t.Errorf("decoded = %+v", decoded)
	}

	buf.Reset()
	RenderTable(&buf, rep)
	if !strings.Contains(buf.String(), "aron") || !strings.Contains(buf.String(), "rem  80.0%") {
		t.Errorf("table output = %q", buf.String())
	}
}

func TestParseJSONBalance(t *testing.T) {
	// DeepSeek shape
	var ds Item
	err := parseJSONBalance(
		[]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"42.50"}]}`),
		instances.UsageSpec{
			BalancePath:  "balance_infos.0.total_balance",
			UnitPath:     "balance_infos.0.currency",
			Unit:         "USD",
			IsActivePath: "is_available",
		},
		&ds,
	)
	if err != nil {
		t.Fatalf("deepseek json_balance: %v", err)
	}
	if ds.Balance == nil || ds.Balance.Remaining != 42.5 || ds.Balance.Unit != "CNY" {
		t.Errorf("ds balance = %+v", ds.Balance)
	}

	// OpenRouter shape (total - used)
	var or Item
	err = parseJSONBalance(
		[]byte(`{"data":{"total_credits":25.0,"total_usage":5.25}}`),
		instances.UsageSpec{
			TotalPath: "data.total_credits",
			UsedPath:  "data.total_usage",
			Unit:      "USD",
		},
		&or,
	)
	if err != nil {
		t.Fatalf("openrouter json_balance: %v", err)
	}
	if or.Balance == nil || or.Balance.Remaining != 19.75 || or.Balance.Unit != "USD" {
		t.Errorf("or balance = %+v", or.Balance)
	}
}
