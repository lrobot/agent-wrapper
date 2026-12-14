package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// The Antigravity CLI pipes a JSON snapshot of the session into the statusline
// command and renders whatever the command prints. This is a port of the
// original jq implementation: same layout, same width rules, same fallbacks.
//
// It exists because a bash + jq + tput script cannot run on Windows: there is
// no reliable way to execute a *.sh from a bare path, and jq/tput live in
// different places on every platform. `agp statusline` is one command string
// that works everywhere agp is installed, with no interpreter on PATH.

type statusLineQuota struct {
	Disabled          *bool    `json:"disabled"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetInSeconds    *float64 `json:"reset_in_seconds"`
}

type statusLineModel struct {
	DisplayName string `json:"display_name"`
	ID          string `json:"id"`
}

type statusLineContext struct {
	UsedPercentage *float64 `json:"used_percentage"`
}

// orderedQuota keeps the key order from the JSON object. jq's min_by returns
// the first minimal entry in document order, so the Go side has to preserve
// that order to produce identical output when two windows tie.
type orderedQuota struct {
	keys   []string
	values map[string]statusLineQuota
}

func (q *orderedQuota) UnmarshalJSON(data []byte) error {
	q.keys = nil
	q.values = nil
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		// null or a non-object: behave like an empty quota map
		return nil
	}
	q.values = make(map[string]statusLineQuota)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			continue
		}
		var entry statusLineQuota
		if err := dec.Decode(&entry); err != nil {
			return err
		}
		q.keys = append(q.keys, key)
		q.values[key] = entry
	}
	_, err = dec.Token() // closing brace
	return err
}

// ranged calls fn for each quota window in document order.
func (q *orderedQuota) ranged(fn func(string, statusLineQuota)) {
	for _, key := range q.keys {
		fn(key, q.values[key])
	}
}

// len reports how many windows the object declared.
func (q *orderedQuota) len() int { return len(q.keys) }

type statusLineInput struct {
	TerminalWidth     *float64          `json:"terminal_width"`
	ConversationTitle string            `json:"conversation_title"`
	SessionID         string            `json:"session_id"`
	Mode              string            `json:"mode"`
	CycleMode         string            `json:"cycle_mode"`
	Model             statusLineModel   `json:"model"`
	ContextWindow     statusLineContext `json:"context_window"`
	Email             string            `json:"email"`
	PlanTier          string            `json:"plan_tier"`
	Quota             orderedQuota      `json:"quota"`
}

var (
	reGoogleAI    = regexp.MustCompile(`(?i)^google\s+ai\s*`)
	reAntigravity = regexp.MustCompile(`^Antigravity\s*`)
	reQuotaSuffix = regexp.MustCompile(`\s*Quota$`)
	reGeminiModel = regexp.MustCompile(`^Gemini [0-9.]+\s*`)
	re5h          = regexp.MustCompile(`5h`)
	reWeekly      = regexp.MustCompile(`weekly`)
)

const (
	fallbackCols  = 80
	statusUnavail = "agy: statusline unavailable"
)

// utf8BOM is stripped before parsing. Windows tooling (PowerShell's
// Encoding.UTF8, some editors) happily prepends it, and a BOM would otherwise
// turn every render into the fallback line.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// runStatusLine renders one status line from the JSON on stdin.
func runStatusLine() int {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		fmt.Println(statusUnavail)
		return 0
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	var in statusLineInput
	if err := json.Unmarshal(raw, &in); err != nil {
		fmt.Println(statusUnavail)
		return 0
	}
	fmt.Println(renderStatusLine(&in, effectiveCols(in.TerminalWidth)))
	return 0
}

// effectiveCols prefers the width the CLI reports, then COLUMNS, then 80.
// The shell version asked tput first, but tput has no terminfo when stdout is
// a pipe, so the observable behaviour there was COLUMNS-or-80 as well.
func effectiveCols(width *float64) int {
	if width != nil && *width > 0 {
		return int(*width)
	}
	if v := os.Getenv("COLUMNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallbackCols
}

// renderStatusLine builds the left/right pair and lays it out for the width.
func renderStatusLine(in *statusLineInput, cols int) string {
	title := statusTitle(in)
	mode := firstNonEmpty(in.Mode, in.CycleMode, "default")
	model := in.Model.DisplayName
	if model == "" {
		model = in.Model.ID
	}
	if model == "" {
		model = "unknown"
	}
	model = reGeminiModel.ReplaceAllString(model, "")

	account := accountLabel(in.Email, in.PlanTier)
	ctx := fmt.Sprintf("ctx:%d%%", roundPct(in.ContextWindow.UsedPercentage))
	q5 := formatQuota(&in.Quota, re5h, "5h")
	qw := formatQuota(&in.Quota, reWeekly, "wk")

	right := fmt.Sprintf("%s:%s", mode, model)
	rightWidth := displayWidth(right)

	left, leftWidth, fitted := fitVariant(cols, rightWidth, [][]string{
		{account, "[" + truncateWidth(title, 30) + "]", ctx, q5, qw},
		{account, "[" + truncateWidth(title, 30) + "]", ctx, qw},
		{account, "[" + truncateWidth(title, 30) + "]", ctx},
		{account, "[" + truncateWidth(title, 18) + "]", ctx},
		{account, "[" + truncateWidth(title, 10) + "]", ctx},
		{account, "[" + truncateWidth(title, 10) + "]"},
		{account},
		{},
	})
	if !fitted {
		right = truncateWidth(right, cols)
		rightWidth = displayWidth(right)
		left, leftWidth = "", 0
	}
	return layoutStatusLine(left, leftWidth, right, rightWidth, cols)
}

// fitVariant returns the first (richest) variant that fits next to the right
// segment. The right segment keeps one column of separation.
func fitVariant(cols, rightWidth int, variants [][]string) (string, int, bool) {
	for _, variant := range variants {
		parts := make([]string, 0, len(variant))
		for _, part := range variant {
			if part != "" {
				parts = append(parts, part)
			}
		}
		left := strings.Join(parts, ",")
		width := displayWidth(left)
		if width+rightWidth+1 <= cols {
			return left, width, true
		}
	}
	return "", 0, false
}

// layoutStatusLine pads between the two halves, or falls back to a comma when
// the terminal is too narrow for padding.
func layoutStatusLine(left string, leftWidth int, right string, rightWidth, cols int) string {
	if left == "" {
		return right
	}
	pad := cols - leftWidth - rightWidth
	if pad > 1 {
		return left + strings.Repeat(" ", pad) + right
	}
	return left + "," + right
}

// statusTitle prefers the conversation title, then a short session id.
func statusTitle(in *statusLineInput) string {
	if in.ConversationTitle != "" {
		return in.ConversationTitle
	}
	id := []rune(in.SessionID)
	if len(id) > 0 {
		if len(id) > 8 {
			id = id[:8]
		}
		return string(id)
	}
	return "untitled"
}

// accountLabel shows the masked email local part and a shortened plan tier.
func accountLabel(email, planTier string) string {
	tier := reQuotaSuffix.ReplaceAllString(reAntigravity.ReplaceAllString(reGoogleAI.ReplaceAllString(planTier, ""), ""), "")
	local := email
	if at := strings.Index(email, "@"); at >= 0 {
		local = email[:at]
	}
	masked := ""
	if local != "" {
		masked = maskString(local)
	}
	switch {
	case masked == "" && tier == "":
		return ""
	case masked == "":
		return tier
	case tier == "":
		return masked
	default:
		return masked + " (" + tier + ")"
	}
}

// formatQuota reports the most-consumed matching quota window.
func formatQuota(quota *orderedQuota, pattern *regexp.Regexp, label string) string {
	var best *statusLineQuota
	quota.ranged(func(key string, entry statusLineQuota) {
		if entry.Disabled != nil && *entry.Disabled {
			return
		}
		if !pattern.MatchString(key) || entry.RemainingFraction == nil {
			return
		}
		if best == nil || *entry.RemainingFraction < *best.RemainingFraction {
			candidate := entry
			best = &candidate
		}
	})
	if best == nil {
		return ""
	}
	pct := int(math.Round(*best.RemainingFraction * 100))
	if elapsed := formatSeconds(best.ResetInSeconds); elapsed != "" {
		return fmt.Sprintf("%s:%d%%(%s)", label, pct, elapsed)
	}
	return fmt.Sprintf("%s:%d%%", label, pct)
}

// formatSeconds renders a duration as 3d4h / 4h5m / 5m.
func formatSeconds(seconds *float64) string {
	if seconds == nil || *seconds <= 0 {
		return ""
	}
	value := *seconds
	days := math.Floor(value / 86400)
	hours := math.Floor(math.Mod(value, 86400) / 3600)
	minutes := math.Floor(math.Mod(value, 3600) / 60)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", int(days), int(hours))
	case hours > 0:
		return fmt.Sprintf("%dh%dm", int(hours), int(minutes))
	default:
		return fmt.Sprintf("%dm", int(minutes))
	}
}

// maskString keeps the ends of a username: ab*cd, or a*d for short names.
func maskString(s string) string {
	runes := []rune(s)
	switch n := len(runes); {
	case n <= 2:
		return s
	case n <= 4:
		return string(runes[:1]) + "*" + string(runes[n-1:])
	default:
		return string(runes[:2]) + "*" + string(runes[n-2:])
	}
}

// truncateWidth cuts a string to max columns, marking the cut with an ellipsis.
func truncateWidth(s string, max int) string {
	width := 0
	var out strings.Builder
	for _, r := range s {
		w := runeWidth(r)
		if width+w > max-1 {
			out.WriteString("…")
			return out.String()
		}
		out.WriteRune(r)
		width += w
	}
	return out.String()
}

// displayWidth sums rune widths; wide CJK and emoji take two columns.
func displayWidth(s string) int {
	width := 0
	for _, r := range s {
		width += runeWidth(r)
	}
	return width
}

// runeWidth mirrors the width table from the shell implementation.
func runeWidth(r rune) int {
	switch {
	case r == 65039, r == 8205, r >= 768 && r <= 879:
		return 0
	case r >= 4352 && r <= 4447,
		r >= 11904 && r <= 12350,
		r >= 12353 && r <= 13311,
		r >= 13312 && r <= 19903,
		r >= 19968 && r <= 40959,
		r >= 40960 && r <= 42191,
		r >= 44032 && r <= 55203,
		r >= 63744 && r <= 64255,
		r >= 65072 && r <= 65103,
		r >= 65280 && r <= 65376,
		r >= 65504 && r <= 65510,
		r >= 126976 && r <= 129791,
		r >= 131072 && r <= 262141:
		return 2
	}
	return 1
}

// roundPct rounds a percentage the way jq's round does (half away from zero).
func roundPct(v *float64) int {
	if v == nil {
		return 0
	}
	return int(math.Round(*v))
}

// firstNonEmpty returns the first non-empty candidate.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
