package usage

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// RenderJSON writes the report as indented JSON.
func RenderJSON(w io.Writer, r Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// RenderYAML writes the report as simple, dependency-free YAML.
func RenderYAML(w io.Writer, r Report) error {
	fmt.Fprintf(w, "fetched_at: %q\n", r.FetchedAt)
	if len(r.Items) == 0 {
		fmt.Fprintln(w, "items: []")
		return nil
	}
	fmt.Fprintln(w, "items:")
	for _, it := range r.Items {
		fmt.Fprintf(w, "  - source: %q\n", it.Source)
		fmt.Fprintf(w, "    name: %q\n", it.Name)
		fmt.Fprintf(w, "    type: %q\n", it.Type)
		if it.Email != "" {
			fmt.Fprintf(w, "    email: %q\n", it.Email)
		}
		if it.Tier != "" {
			fmt.Fprintf(w, "    tier: %q\n", it.Tier)
		}
		if it.IsValid != nil {
			fmt.Fprintf(w, "    is_valid: %v\n", *it.IsValid)
		}
		if it.Balance != nil {
			fmt.Fprintln(w, "    balance:")
			fmt.Fprintf(w, "      remaining: %.4f\n", it.Balance.Remaining)
			fmt.Fprintf(w, "      unit: %q\n", it.Balance.Unit)
		}
		if len(it.Windows) > 0 {
			fmt.Fprintln(w, "    windows:")
			for _, win := range it.Windows {
				fmt.Fprintf(w, "      - window: %q\n", win.Window)
				fmt.Fprintf(w, "        used_percent: %.1f\n", win.UsedPercent)
				fmt.Fprintf(w, "        remaining_percent: %.1f\n", win.RemainingPercent)
				if win.Used != nil {
					fmt.Fprintf(w, "        used: %.0f\n", *win.Used)
				}
				if win.Limit != nil {
					fmt.Fprintf(w, "        limit: %.0f\n", *win.Limit)
				}
				if win.ResetAt != "" {
					fmt.Fprintf(w, "        reset_at: %q\n", win.ResetAt)
				}
				if win.ResetIn != "" {
					fmt.Fprintf(w, "        reset_in: %q\n", win.ResetIn)
					fmt.Fprintf(w, "        reset_in_seconds: %d\n", win.ResetInSeconds)
				}
			}
		}
		if it.Error != "" {
			fmt.Fprintf(w, "    error: %q\n", it.Error)
		}
	}
	return nil
}

// RenderTable writes a human-readable summary table.
func RenderTable(w io.Writer, r Report) {
	if len(r.Items) == 0 {
		fmt.Fprintln(w, "no usage sources enabled")
		return
	}
	for _, it := range r.Items {
		header := fmt.Sprintf("%-14s [%s/%s]", it.Name, it.Source, it.Type)
		if it.Tier != "" {
			header += fmt.Sprintf(" (%s)", it.Tier)
		}
		if it.Email != "" {
			header += fmt.Sprintf(" <%s>", it.Email)
		}
		fmt.Fprintln(w, header)

		if it.Error != "" {
			fmt.Fprintf(w, "  error: %s\n", it.Error)
		}
		if it.Balance != nil {
			status := "active"
			if it.IsValid != nil && !*it.IsValid {
				status = "inactive"
			}
			fmt.Fprintf(w, "  balance: %.4f %s (%s)\n", it.Balance.Remaining, it.Balance.Unit, status)
		}
		for _, win := range it.Windows {
			parts := []string{
				fmt.Sprintf("  %-8s rem %5.1f%% (used %5.1f%%)", win.Window, win.RemainingPercent, win.UsedPercent),
			}
			if win.Limit != nil && win.Used != nil {
				parts = append(parts, fmt.Sprintf("[%.0f/%.0f]", *win.Used, *win.Limit))
			}
			if win.ResetIn != "" {
				parts = append(parts, fmt.Sprintf("reset in %s", win.ResetIn))
			}
			if win.ResetAt != "" {
				parts = append(parts, fmt.Sprintf("(%s)", win.ResetAt))
			}
			fmt.Fprintln(w, strings.Join(parts, "  "))
		}
	}
}
