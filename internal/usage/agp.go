package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type agpUsageAllReport struct {
	FetchedAt string `json:"fetched_at"`
	Accounts  []struct {
		Account string `json:"account"`
		Email   string `json:"email"`
		Plan    string `json:"plan"`
		Groups  []struct {
			Name    string `json:"name"`
			Buckets []struct {
				ID               string  `json:"id"`
				Name             string  `json:"name"`
				Window           string  `json:"window"`
				RemainingPercent float64 `json:"remaining_percent"`
				ResetTime        string  `json:"reset_time"`
				ResetIn          string  `json:"reset_in"`
				ResetInSeconds   int64   `json:"reset_in_seconds"`
			} `json:"buckets"`
		} `json:"groups"`
		Errors []struct {
			Scope   string `json:"scope"`
			Message string `json:"message"`
		} `json:"errors"`
	} `json:"accounts"`
}

func findAGPBinary() (string, error) {
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "agp")
		if info, statErr := os.Stat(sibling); statErr == nil && !info.IsDir() {
			return sibling, nil
		}
	}
	return exec.LookPath("agp")
}

// FetchAGP invokes `agp usage --json` and maps each account into unified Items.
func FetchAGP(ctx context.Context) ([]Item, error) {
	bin, err := findAGPBinary()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, "usage", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agp usage --json: %w", err)
	}
	return parseAGPUsageJSON(out)
}

func parseAGPUsageJSON(raw []byte) ([]Item, error) {
	var report agpUsageAllReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("parse agp usage --json: %w", err)
	}

	items := make([]Item, 0, len(report.Accounts))
	for _, acc := range report.Accounts {
		item := Item{
			Source: "agp",
			Name:   acc.Account,
			Type:   "antigravity",
			Email:  acc.Email,
			Tier:   acc.Plan,
		}
		seen := map[string]bool{}
		for _, grp := range acc.Groups {
			for _, b := range grp.Buckets {
				label := firstString(b.Window, b.ID, b.Name)
				if label == "" || seen[label] {
					continue
				}
				seen[label] = true
				remPct := math.Round(b.RemainingPercent*10) / 10
				usedPct := math.Round((100-remPct)*10) / 10
				resetAt := b.ResetTime
				if resetAt != "" {
					if t, err := time.Parse(time.RFC3339, resetAt); err == nil {
						resetAt = t.Local().Format(time.RFC3339)
					}
				}
				item.Windows = append(item.Windows, Window{
					Window:           label,
					UsedPercent:      usedPct,
					RemainingPercent: remPct,
					ResetAt:          resetAt,
					ResetIn:          b.ResetIn,
					ResetInSeconds:   b.ResetInSeconds,
				})
			}
		}
		if len(acc.Errors) > 0 {
			msgs := make([]string, 0, len(acc.Errors))
			for _, e := range acc.Errors {
				msgs = append(msgs, strings.TrimSpace(e.Scope+": "+e.Message))
			}
			item.Error = strings.Join(msgs, "; ")
		}
		items = append(items, item)
	}
	return items, nil
}
