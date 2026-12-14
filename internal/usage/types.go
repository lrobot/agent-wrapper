// Package usage fetches and normalizes quota, rate-limit windows, balance, and
// reset deadlines across ~/.agent_instances.toml instances and agp accounts.
package usage

// Report is the top-level output contract for agusage --json / --yaml.
type Report struct {
	FetchedAt string `json:"fetched_at"`
	Items     []Item `json:"items"`
}

// Item is one instance or agp account in the unified usage report.
type Item struct {
	Source  string   `json:"source"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Email   string   `json:"email,omitempty"`
	Tier    string   `json:"tier,omitempty"`
	IsValid *bool    `json:"is_valid,omitempty"`
	Windows []Window `json:"windows,omitempty"`
	Balance *Balance `json:"balance,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// Window represents one rate-limit or quota window (e.g. 5h, 7d, 1m).
type Window struct {
	Window           string   `json:"window"`
	UsedPercent      float64  `json:"used_percent"`
	RemainingPercent float64  `json:"remaining_percent"`
	Used             *float64 `json:"used,omitempty"`
	Limit            *float64 `json:"limit,omitempty"`
	Unit             string   `json:"unit,omitempty"`
	ResetAt          string   `json:"reset_at,omitempty"`
	ResetIn          string   `json:"reset_in,omitempty"`
	ResetInSeconds   int64    `json:"reset_in_seconds,omitempty"`
}

// Balance represents a monetary or credit balance (e.g. tm /user/balance).
type Balance struct {
	Remaining float64 `json:"remaining"`
	Unit      string  `json:"unit"`
}
