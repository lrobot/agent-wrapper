package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lrobot/cld/internal/instances"
)

// FetchInstance queries usage/balance for one configured instance.
func FetchInstance(ctx context.Context, inst *instances.Instance, now time.Time) Item {
	item := Item{
		Source: "instance",
		Name:   inst.Name,
		Type:   inst.TypeName,
	}

	adapter := inst.UsageAdapter
	if adapter == "" {
		adapter = inst.TypeName
	}

	token, err := resolveCredential(ctx, inst)
	if err != nil {
		item.Error = err.Error()
		return item
	}

	switch adapter {
	case "bigmodel":
		fetchBigModel(ctx, inst, token, now, &item)
	case "kimi":
		fetchKimi(ctx, inst, token, now, &item)
	case "claude_oauth":
		fetchClaudeOAuth(ctx, inst, token, now, &item)
	case "json_balance":
		fetchJSONBalance(ctx, inst, token, &item)
	case "tm":
		fetchTM(ctx, inst, token, &item)
	case "deepseek":
		fetchDeepSeek(ctx, inst, token, &item)
	case "openrouter":
		fetchOpenRouter(ctx, inst, token, &item)
	default:
		item.Error = fmt.Sprintf("unsupported usage adapter %q", adapter)
	}
	return item
}

func makeWindow(label string, usedPct float64, resetAt *time.Time, now time.Time) Window {
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	usedPct = math.Round(usedPct*10) / 10
	remPct := math.Round((100-usedPct)*10) / 10

	w := Window{
		Window:           label,
		UsedPercent:      usedPct,
		RemainingPercent: remPct,
	}
	if resetAt != nil {
		w.ResetAt = resetAt.Local().Format(time.RFC3339)
		if d := resetAt.Sub(now); d > 0 {
			w.ResetInSeconds = int64(d.Seconds())
			w.ResetIn = formatDuration(d)
		} else {
			w.ResetIn = "0m"
		}
	}
	return w
}

func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	totalMins := int64(d.Minutes())
	days := totalMins / (24 * 60)
	hours := (totalMins % (24 * 60)) / 60
	mins := totalMins % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

func firstString(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---- bigmodel ---------------------------------------------------------------

func fetchBigModel(ctx context.Context, inst *instances.Instance, token string, now time.Time, item *Item) {
	base := firstString(inst.BaseURL, "https://open.bigmodel.cn")
	u := firstString(inst.UsageURL, strings.TrimRight(base, "/")+"/api/monitor/usage/quota/limit")
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "raw")

	headers := map[string]string{}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, u, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseBigModel(body, now, item); err != nil {
		item.Error = err.Error()
	}
}

func parseBigModel(body []byte, now time.Time, item *Item) error {
	var resp struct {
		Data struct {
			Level  string `json:"level"`
			Limits []struct {
				Type          string  `json:"type"`
				Percentage    float64 `json:"percentage"`
				NextResetTime int64   `json:"nextResetTime"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("bigmodel parse: %w", err)
	}
	type entry struct {
		pct   float64
		reset int64
	}
	var entries []entry
	for _, l := range resp.Data.Limits {
		if l.Type == "TOKENS_LIMIT" {
			entries = append(entries, entry{pct: l.Percentage, reset: l.NextResetTime})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].reset < entries[j].reset })
	if len(entries) < 2 {
		return fmt.Errorf("bigmodel: expected at least 2 TOKENS_LIMIT entries, got %d", len(entries))
	}
	item.Tier = resp.Data.Level
	t5 := time.UnixMilli(entries[0].reset)
	t7 := time.UnixMilli(entries[1].reset)
	var r5, r7 *time.Time
	if entries[0].reset > 0 {
		r5 = &t5
	}
	if entries[1].reset > 0 {
		r7 = &t7
	}
	item.Windows = []Window{
		makeWindow("5h", entries[0].pct, r5, now),
		makeWindow("7d", entries[1].pct, r7, now),
	}
	return nil
}

// ---- kimi -------------------------------------------------------------------

func fetchKimi(ctx context.Context, inst *instances.Instance, token string, now time.Time, item *Item) {
	base := strings.TrimRight(firstString(inst.BaseURL, "https://api.kimi.com/coding"), "/")
	defaultURL := base + "/v1/usages"
	if strings.HasSuffix(base, "/v1") {
		defaultURL = base + "/usages"
	}
	u := firstString(inst.UsageURL, defaultURL)
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "bearer")

	headers := map[string]string{
		"User-Agent": "KimiCLI/1.6",
	}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, u, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseKimi(body, now, item); err != nil {
		item.Error = err.Error()
	}
}

type kimiDetail struct {
	Limit     string `json:"limit"`
	Used      string `json:"used"`
	Remaining string `json:"remaining"`
	ResetTime string `json:"resetTime"`
}

type kimiRatioWindow struct {
	UsedRatio float64 `json:"used_ratio"`
	ResetTime string  `json:"reset_time"`
}

func parseKimi(body []byte, now time.Time, item *Item) error {
	var resp struct {
		User struct {
			Membership struct {
				Level string `json:"level"`
			} `json:"membership"`
		} `json:"user"`
		Usage  *kimiDetail `json:"usage"`
		Limits []struct {
			Window struct {
				Duration int `json:"duration"`
			} `json:"window"`
			Detail *kimiDetail `json:"detail"`
		} `json:"limits"`
		Usages struct {
			Limit5h         *kimiRatioWindow `json:"limit_5h"`
			Limit7d         *kimiRatioWindow `json:"limit_7d"`
			LimitMonthTotal *kimiRatioWindow `json:"limit_month_total"`
			LimitMonthCode  *kimiRatioWindow `json:"limit_month_code"`
		} `json:"usages"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("kimi parse: %w", err)
	}
	item.Tier = resp.User.Membership.Level

	var windows []Window
	var fiveDetail *kimiDetail
	for _, l := range resp.Limits {
		if l.Window.Duration == 300 && l.Detail != nil {
			fiveDetail = l.Detail
			break
		}
	}
	if fiveDetail != nil {
		windows = append(windows, kimiDetailWindow("5h", *fiveDetail, true, now))
	} else if resp.Usages.Limit5h != nil {
		windows = append(windows, kimiRatioToWindow("5h", *resp.Usages.Limit5h, now))
	}

	if resp.Usage != nil {
		windows = append(windows, kimiDetailWindow("7d", *resp.Usage, false, now))
	} else if resp.Usages.Limit7d != nil {
		windows = append(windows, kimiRatioToWindow("7d", *resp.Usages.Limit7d, now))
	}

	if resp.Usages.LimitMonthTotal != nil {
		windows = append(windows, kimiRatioToWindow("1m", *resp.Usages.LimitMonthTotal, now))
	}
	if resp.Usages.LimitMonthCode != nil {
		windows = append(windows, kimiRatioToWindow("1m_code", *resp.Usages.LimitMonthCode, now))
	}

	item.Windows = windows
	return nil
}

func kimiDetailWindow(label string, d kimiDetail, deriveUsedFromRem bool, now time.Time) Window {
	limitVal, _ := strconv.ParseFloat(d.Limit, 64)
	usedVal, _ := strconv.ParseFloat(d.Used, 64)
	if deriveUsedFromRem && d.Used == "" && limitVal > 0 {
		remVal, _ := strconv.ParseFloat(d.Remaining, 64)
		if remVal <= limitVal {
			usedVal = limitVal - remVal
		}
	}
	var pct float64
	if limitVal > 0 {
		pct = (usedVal / limitVal) * 100
	}
	var resetAt *time.Time
	if d.ResetTime != "" {
		if t, err := time.Parse(time.RFC3339, d.ResetTime); err == nil {
			resetAt = &t
		}
	}
	w := makeWindow(label, pct, resetAt, now)
	if limitVal > 0 {
		w.Used = &usedVal
		w.Limit = &limitVal
	}
	return w
}

func kimiRatioToWindow(label string, rw kimiRatioWindow, now time.Time) Window {
	var resetAt *time.Time
	if rw.ResetTime != "" {
		if t, err := time.Parse(time.RFC3339, rw.ResetTime); err == nil {
			resetAt = &t
		}
	}
	return makeWindow(label, rw.UsedRatio*100, resetAt, now)
}

// ---- claude_oauth -----------------------------------------------------------

func fetchClaudeOAuth(ctx context.Context, inst *instances.Instance, token string, now time.Time, item *Item) {
	if inst.UsageProxy == "" {
		item.Error = "claude_oauth requires usage_proxy (refusing direct call)"
		return
	}
	base := firstString(inst.BaseURL, "https://api.anthropic.com")
	u := firstString(inst.UsageURL, strings.TrimRight(base, "/")+"/api/oauth/usage")
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "bearer")

	headers := map[string]string{
		"anthropic-beta": "oauth-2025-04-20",
	}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, u, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseClaudeOAuth(body, now, item); err != nil {
		item.Error = err.Error()
	}
}

type claudeWindow struct {
	Utilization *float64 `json:"utilization"`
	UtilizedPct *float64 `json:"utilized_pct"`
	ResetsAt    any      `json:"resets_at"`
}

func parseClaudeOAuth(body []byte, now time.Time, item *Item) error {
	var resp struct {
		FiveHour *claudeWindow `json:"five_hour"`
		SevenDay *claudeWindow `json:"seven_day"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("claude_oauth parse: %w", err)
	}
	if resp.FiveHour == nil || resp.SevenDay == nil {
		return fmt.Errorf("claude_oauth: missing five_hour/seven_day")
	}
	item.Windows = []Window{
		claudeWinToWindow("5h", resp.FiveHour, now),
		claudeWinToWindow("7d", resp.SevenDay, now),
	}
	return nil
}

func claudeWinToWindow(label string, cw *claudeWindow, now time.Time) Window {
	var pct float64
	if cw.Utilization != nil {
		pct = *cw.Utilization
	} else if cw.UtilizedPct != nil {
		pct = *cw.UtilizedPct
	}
	var resetAt *time.Time
	switch v := cw.ResetsAt.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			resetAt = &t
		} else if t, err := time.Parse(time.RFC3339, v); err == nil {
			resetAt = &t
		}
	case float64:
		if v > 0 {
			t := time.Unix(int64(v), 0)
			resetAt = &t
		}
	}
	return makeWindow(label, pct, resetAt, now)
}

// ---- json_balance (declarative JSON balance/credits extractor) --------------

func fetchJSONBalance(ctx context.Context, inst *instances.Instance, token string, item *Item) {
	if inst.UsageURL == "" {
		item.Error = "json_balance: usage url is required"
		return
	}
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "bearer")

	headers := map[string]string{}
	for k, v := range inst.UsageSpec.Headers {
		headers[k] = v
	}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, inst.UsageURL, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseJSONBalance(body, inst.UsageSpec, item); err != nil {
		item.Error = err.Error()
	}
}

func parseJSONBalance(body []byte, spec instances.UsageSpec, item *Item) error {
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("json_balance parse: %w", err)
	}

	valid := true
	if spec.IsActivePath != "" {
		if v, ok := lookupPath(doc, spec.IsActivePath); ok {
			if b, ok := v.(bool); ok {
				valid = b
			}
		}
	}
	item.IsValid = &valid

	unit := firstString(spec.Unit, "USD")
	if spec.UnitPath != "" {
		if v, ok := lookupPath(doc, spec.UnitPath); ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				unit = strings.TrimSpace(s)
			}
		}
	}

	if spec.BalancePath != "" {
		if v, ok := lookupPath(doc, spec.BalancePath); ok {
			if f, ok := toFloat(v); ok {
				item.Balance = &Balance{
					Remaining: math.Round(f*10000) / 10000,
					Unit:      unit,
				}
				return nil
			}
		}
	}

	if spec.TotalPath != "" {
		totalVal, okT := lookupPath(doc, spec.TotalPath)
		totalF, okTF := toFloat(totalVal)
		var usedF float64
		if spec.UsedPath != "" {
			if usedVal, okU := lookupPath(doc, spec.UsedPath); okU {
				usedF, _ = toFloat(usedVal)
			}
		}
		if okT && okTF {
			rem := math.Round((totalF-usedF)*10000) / 10000
			if spec.IsActivePath == "" {
				v := rem > 0 || totalF == 0
				item.IsValid = &v
			}
			item.Balance = &Balance{
				Remaining: rem,
				Unit:      unit,
			}
			return nil
		}
	}

	return fmt.Errorf("json_balance: could not extract balance from response")
}

func lookupPath(doc any, dotPath string) (any, bool) {
	cur := doc
	for _, seg := range strings.Split(dotPath, ".") {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// ---- tm / deepseek (balance) ------------------------------------------------

func fetchTM(ctx context.Context, inst *instances.Instance, token string, item *Item) {
	if inst.BaseURL == "" && inst.UsageURL == "" {
		item.Error = "tm: base_url or usage_url is required"
		return
	}
	u := firstString(inst.UsageURL, strings.TrimRight(inst.BaseURL, "/")+"/api/v3/user/balance")
	fetchBalance(ctx, inst, u, token, "cc-switch/1.0", item)
}

func fetchDeepSeek(ctx context.Context, inst *instances.Instance, token string, item *Item) {
	base := firstString(inst.BaseURL, "https://api.deepseek.com")
	u := firstString(inst.UsageURL, strings.TrimRight(base, "/")+"/user/balance")
	fetchBalance(ctx, inst, u, token, "cc-switch/1.0", item)
}

func fetchBalance(ctx context.Context, inst *instances.Instance, rawURL, token, ua string, item *Item) {
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "bearer")

	headers := map[string]string{}
	if ua != "" {
		headers["User-Agent"] = ua
	}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, rawURL, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseTM(body, item); err != nil {
		item.Error = err.Error()
	}
}

func parseTM(body []byte, item *Item) error {
	var resp struct {
		IsActive     *bool    `json:"is_active"`
		IsAvailable  *bool    `json:"is_available"`
		Balance      *float64 `json:"balance"`
		Unit         string   `json:"unit"`
		Currency     string   `json:"currency"`
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("tm parse: %w", err)
	}
	valid := true
	if resp.IsActive != nil {
		valid = *resp.IsActive
	} else if resp.IsAvailable != nil {
		valid = *resp.IsAvailable
	}
	item.IsValid = &valid

	unit := firstString(resp.Unit, resp.Currency, "USD")
	if resp.Balance != nil {
		item.Balance = &Balance{
			Remaining: *resp.Balance,
			Unit:      unit,
		}
		return nil
	}
	if len(resp.BalanceInfos) > 0 {
		if val, err := strconv.ParseFloat(resp.BalanceInfos[0].TotalBalance, 64); err == nil {
			item.Balance = &Balance{
				Remaining: val,
				Unit:      firstString(resp.BalanceInfos[0].Currency, unit),
			}
		}
	}
	return nil
}

// ---- openrouter (/v1/credits) -----------------------------------------------

func fetchOpenRouter(ctx context.Context, inst *instances.Instance, token string, item *Item) {
	base := strings.TrimRight(firstString(inst.BaseURL, "https://openrouter.ai/api"), "/")
	defaultURL := base + "/v1/credits"
	if strings.HasSuffix(base, "/v1") {
		defaultURL = base + "/credits"
	}
	u := firstString(inst.UsageURL, defaultURL)
	method := firstString(inst.UsageMethod, http.MethodGet)
	authMode := firstString(inst.UsageAuth, "bearer")

	headers := map[string]string{}
	applyAuthHeader(headers, authMode, token)

	body, err := doHTTP(ctx, method, u, headers, inst.UsageProxy)
	if err != nil {
		item.Error = err.Error()
		return
	}
	if err := parseOpenRouter(body, item); err != nil {
		item.Error = err.Error()
	}
}

func parseOpenRouter(body []byte, item *Item) error {
	var resp struct {
		Data struct {
			TotalCredits float64 `json:"total_credits"`
			TotalUsage   float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("openrouter parse: %w", err)
	}
	rem := math.Round((resp.Data.TotalCredits-resp.Data.TotalUsage)*10000) / 10000
	valid := rem > 0 || resp.Data.TotalCredits == 0
	item.IsValid = &valid
	item.Balance = &Balance{
		Remaining: rem,
		Unit:      "USD",
	}
	return nil
}
