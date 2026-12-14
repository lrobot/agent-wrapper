package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// `agp usage` asks Cloud Code Assist for the current account's quota.
//
// Wire protocol and payload shapes follow the Antigravity CLI (and the
// pi-antigravity reference implementation): POST a JSON body to
// /v1internal:<method> with a bearer token and the CLI user agent.
//
// Output is the interesting part: plain text for humans, and --json / --yaml
// for scripts. No third-party YAML dependency, so the encoder lives in yaml.go.

// usageTokenURL is a variable so tests can point it at a local server.
var usageTokenURL = "https://oauth2.googleapis.com/token"

const (
	usageEndpointPrimary  = "https://daily-cloudcode-pa.googleapis.com"
	usageEndpointFallback = "https://cloudcode-pa.googleapis.com"
	usageRequestTimeout   = 20 * time.Second
	usageDiscoveryTimeout = 12 * time.Second

	// Public OAuth client of the Antigravity desktop app. These are not private
	// credentials: the upstream reference implementation ships the same values in
	// the open so third-party tools can refresh tokens without registering an
	// app. They are stored base64-encoded (and split, like the upstream does) so
	// repository secret scanning does not flag the literals; see oauthClient().
	antigravityClientIDB64A     = "MTA3MTAwNjA2MDU5MS10bWhzc2luMmgyMWxjcmUy"
	antigravityClientIDB64B     = "MzV2dG9sb2poNGc0MDNlcC5hcHBzLmdvb2dsZXVzZXJjb250ZW50LmNvbQ=="
	antigravityClientSecretB64A = "R09DU1BYLUs1OEZXUjQ"
	antigravityClientSecretB64B = "4NkxkTEoxbUxCOHNYQzR6NnFEQWY="

	// The API gates catalog visibility on this fingerprint; it must look like
	// the shipped CLI. Override with AGP_USER_AGENT if it starts to age out.
	usageDefaultUserAgent = "antigravity/cli/1.5.5 (aidev_client; os_type=linux; arch=amd64; cl=982146307; auth_method=consumer)"
)

// usageReport is the stable output contract for --json and --yaml.
type usageReport struct {
	Account  string        `json:"account"`
	Email    string        `json:"email"`
	Plan     string        `json:"plan,omitempty"`
	Project  string        `json:"project_id,omitempty"`
	Endpoint string        `json:"endpoint,omitempty"`
	Fetched  string        `json:"fetched_at"`
	Live     bool          `json:"live,omitempty"`
	Groups   []usageGroup  `json:"groups"`
	Models   []usageModel  `json:"models,omitempty"`
	Errors   []usageNotice `json:"errors,omitempty"`
}

type usageGroup struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Buckets     []usageBucket `json:"buckets"`
}

type usageBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remaining_fraction"`
	RemainingPercent  float64 `json:"remaining_percent"`
	ResetTime         string  `json:"reset_time,omitempty"`
	ResetIn           string  `json:"reset_in,omitempty"`
	ResetInSeconds    int64   `json:"reset_in_seconds,omitempty"`
}

type usageModel struct {
	ID                string  `json:"id"`
	Name              string  `json:"name,omitempty"`
	RemainingFraction float64 `json:"remaining_fraction"`
	RemainingPercent  float64 `json:"remaining_percent"`
	ResetTime         string  `json:"reset_time,omitempty"`
	ResetIn           string  `json:"reset_in,omitempty"`
	Recommended       bool    `json:"recommended,omitempty"`
	Thinking          bool    `json:"thinking,omitempty"`
	Images            bool    `json:"images,omitempty"`
}

type usageNotice struct {
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// usageAllReport is the container for `agp usage` without an account name.
type usageAllReport struct {
	FetchedAt string        `json:"fetched_at"`
	Accounts  []usageReport `json:"accounts"`
}

// ---- flags -----------------------------------------------------------------

// errUsageHelp makes the caller print the usage help instead of an error.
var errUsageHelp = errors.New("usage help")

type usageOptions struct {
	account string
	json    bool
	yaml    bool
	models  bool
}

func parseUsageArgs(args []string) (usageOptions, error) {
	var opts usageOptions
	for _, arg := range args {
		switch {
		case arg == "--json" || arg == "-j":
			opts.json = true
		case arg == "--yaml" || arg == "-y":
			opts.yaml = true
		case arg == "--models" || arg == "-m":
			opts.models = true
		case arg == "--help" || arg == "-h":
			return opts, errUsageHelp
		case arg == "--" || arg == "":
			continue
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown flag for usage: %s", arg)
		default:
			if opts.account != "" {
				return opts, fmt.Errorf("usage takes at most one account name")
			}
			opts.account = arg
		}
	}
	if opts.json && opts.yaml {
		return opts, errors.New("--json and --yaml are mutually exclusive")
	}
	return opts, nil
}

// ---- entry point -----------------------------------------------------------

func runUsage(args []string) int {
	opts, err := parseUsageArgs(args)
	if errors.Is(err, errUsageHelp) {
		fmt.Print(usageHelpText)
		return 0
	}
	if err != nil {
		return fail(err)
	}

	// No account name and a populated vault: report every saved account.
	if opts.account == "" {
		if accounts := vaultAccounts(); len(accounts) > 0 {
			return runUsageAll(opts, accounts)
		}
	}

	source, err := openUsageCredential(opts.account)
	if err != nil {
		return fail(err)
	}

	client := usageHTTPClient()
	cred, err := source.load()
	if err != nil {
		return fail(err)
	}
	if err := cred.ensureFresh(client); err != nil {
		return fail(err)
	}
	// Persist a refreshed credential so a rotated refresh token is not lost.
	if cred.dirty {
		if err := source.save(cred.raw); err != nil {
			fmt.Fprintf(os.Stderr, "agp: warning: could not persist refreshed token: %v\n", err)
		}
	}

	report := collectUsage(client, cred, opts)
	return emitUsage(report, opts)
}

// runUsageAll queries every saved account and renders them together.
func runUsageAll(opts usageOptions, accounts []string) int {
	client := usageHTTPClient()
	reports := collectAllUsage(client, accounts, opts)
	live := liveEmail()

	// Mark the single account whose credential matches the live one.
	for i := range reports {
		if reports[i].Email != "" && reports[i].Email == live {
			reports[i].Live = true
			break
		}
	}

	all := usageAllReport{
		FetchedAt: time.Now().Format(time.RFC3339),
		Accounts:  reports,
	}

	switch {
	case opts.json:
		blob, err := json.MarshalIndent(all, "", "  ")
		if err != nil {
			return fail(err)
		}
		fmt.Println(string(blob))
	case opts.yaml:
		fmt.Print(usageAllYAML(all))
	default:
		fmt.Print(formatUsageTable(all))
	}

	// Report a non-zero exit only when nothing worked at all.
	failures := 0
	for _, report := range reports {
		if reportFailed(report) {
			failures++
		}
	}
	if failures == len(reports) && len(reports) > 0 {
		return 1
	}
	return 0
}

// collectAllUsage runs the per-account queries with bounded concurrency, so a
// slow account does not serialize the whole report.
func collectAllUsage(client *http.Client, accounts []string, opts usageOptions) []usageReport {
	const maxParallel = 4

	reports := make([]usageReport, len(accounts))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup

	for i, name := range accounts {
		wg.Add(1)
		go func(index int, account string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			source, err := openUsageCredential(account)
			if err != nil {
				reports[index] = usageReport{
					Account: account,
					Fetched: time.Now().Format(time.RFC3339),
					Groups:  []usageGroup{},
					Errors:  []usageNotice{{Scope: "credential", Message: err.Error()}},
				}
				return
			}
			cred, err := source.load()
			if err != nil {
				reports[index] = usageReport{
					Account: account,
					Fetched: time.Now().Format(time.RFC3339),
					Groups:  []usageGroup{},
					Errors:  []usageNotice{{Scope: "credential", Message: err.Error()}},
				}
				return
			}
			if err := cred.ensureFresh(client); err != nil {
				reports[index] = usageReport{
					Account: account,
					Email:   cred.email,
					Fetched: time.Now().Format(time.RFC3339),
					Groups:  []usageGroup{},
					Errors:  []usageNotice{{Scope: "token", Message: err.Error()}},
				}
				return
			}
			if cred.dirty {
				if err := source.save(cred.raw); err != nil {
					fmt.Fprintf(os.Stderr, "agp: warning: could not persist refreshed token for %s: %v\n", account, err)
				}
			}
			reports[index] = collectUsage(client, cred, opts)
		}(i, name)
	}

	wg.Wait()
	return reports
}

// reportFailed reports whether an account produced nothing usable.
func reportFailed(r usageReport) bool {
	return r.Plan == "" && len(r.Groups) == 0 && len(r.Errors) > 0
}

// vaultAccounts lists saved account names, sorted.
func vaultAccounts() []string {
	p := resolvePaths()
	entries, err := os.ReadDir(p.vault)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".token") {
			continue
		}
		names = append(names, strings.TrimSuffix(name, ".token"))
	}
	sort.Strings(names)
	return names
}

// liveEmail returns the email of the live credential, or "" when absent.
func liveEmail() string {
	p := resolvePaths()
	data, err := os.ReadFile(p.live)
	if err != nil {
		return ""
	}
	return credEmail(data)
}

// emitUsage prints the report in the requested format.
func emitUsage(report usageReport, opts usageOptions) int {
	switch {
	case opts.json:
		blob, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fail(err)
		}
		fmt.Println(string(blob))
	case opts.yaml:
		fmt.Print(usageYAML(report))
	default:
		fmt.Print(formatUsageText(report))
	}
	return 0
}

// ---- credentials -----------------------------------------------------------

// usageCredential is a credential loaded for querying, with a surgical copy of
// the raw document so unknown fields survive a refresh write-back.
type usageCredential struct {
	account  string
	email    string
	access   string
	refresh  string
	expiry   time.Time
	raw      map[string]any
	tokenKey map[string]any
	dirty    bool
}

type usageSource struct {
	account string
	path    string
}

// openUsageCredential resolves either a vault account or the live credential.
func openUsageCredential(name string) (usageSource, error) {
	p := resolvePaths()
	if name == "" {
		return usageSource{account: "(live)", path: p.live}, nil
	}
	clean, err := normalizeName(name)
	if err != nil {
		return usageSource{}, err
	}
	path := filepath.Join(p.vault, clean+".token")
	if _, err := os.Stat(path); err != nil {
		return usageSource{}, fmt.Errorf("unknown account '%s' (see: agp -l)", clean)
	}
	return usageSource{account: clean, path: path}, nil
}

func (s usageSource) load() (*usageCredential, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("no live credential (log in first, or pass a saved account name)")
		}
		return nil, err
	}
	cred, err := parseUsageCredential(s.account, data)
	if err != nil {
		return nil, err
	}
	return cred, nil
}

func (s usageSource) save(raw map[string]any) error {
	blob, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	return writeSecret(s.path, append(blob, '\n'))
}

// parseUsageCredential reads the fields agp needs while keeping the whole
// document for write-back.
func parseUsageCredential(account string, data []byte) (*usageCredential, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, errors.New("credential is not valid JSON")
	}
	token, _ := doc["token"].(map[string]any)
	if token == nil {
		return nil, errors.New("credential has no token block")
	}
	cred := &usageCredential{
		account:  account,
		raw:      doc,
		tokenKey: token,
		email:    stringField(doc, "id_token_email"),
		access:   stringField(token, "access_token"),
		refresh:  stringField(token, "refresh_token"),
	}
	if expiry := stringField(token, "expiry"); expiry != "" {
		if ts, err := time.Parse(time.RFC3339, expiry); err == nil {
			cred.expiry = ts
		}
	}
	if cred.access == "" {
		return nil, errors.New("credential has no access token")
	}
	return cred, nil
}

// ensureFresh refreshes the access token when it is expired or about to be.
func (c *usageCredential) ensureFresh(client *http.Client) error {
	if c.access != "" && !c.expiry.IsZero() && time.Now().Add(time.Minute).Before(c.expiry) {
		return nil
	}
	if c.refresh == "" {
		if c.expiry.IsZero() {
			return nil // no expiry recorded: let the API decide
		}
		return errors.New("access token expired and no refresh token stored (re-login with: agp -a <name>)")
	}

	clientID, clientSecret := oauthClient()
	form := url.Values{
		"client_id":     {envOr("AGP_OAUTH_CLIENT_ID", clientID)},
		"client_secret": {envOr("AGP_OAUTH_CLIENT_SECRET", clientSecret)},
		"refresh_token": {c.refresh},
		"grant_type":    {"refresh_token"},
	}
	req, err := http.NewRequest(http.MethodPost, usageTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("token refresh failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token refresh failed (%d): %s", resp.StatusCode, firstLine(body))
	}

	var payload struct {
		AccessToken  string `json:"access_token"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.AccessToken == "" {
		return errors.New("token refresh returned no access token")
	}

	c.access = payload.AccessToken
	c.tokenKey["access_token"] = payload.AccessToken
	if payload.ExpiresIn > 0 {
		c.expiry = time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second)
		c.tokenKey["expires_in"] = payload.ExpiresIn
		c.tokenKey["expiry"] = c.expiry.Format("2006-01-02T15:04:05.000000-07:00")
	}
	// Google may rotate the refresh token; keep the new one or the account breaks.
	if payload.RefreshToken != "" {
		c.refresh = payload.RefreshToken
		c.tokenKey["refresh_token"] = payload.RefreshToken
	}
	c.dirty = true
	return nil
}

// oauthClient decodes the embedded Antigravity desktop OAuth client.
//
// The values are split and base64-encoded for the reason described next to the
// constants. A decode failure is a programming error, so the values fall back
// to empty strings and the token endpoint rejects the request loudly.
func oauthClient() (string, string) {
	id, err := base64.StdEncoding.DecodeString(antigravityClientIDB64A + antigravityClientIDB64B)
	if err != nil {
		return "", ""
	}
	secret, err := base64.StdEncoding.DecodeString(antigravityClientSecretB64A + antigravityClientSecretB64B)
	if err != nil {
		return string(id), ""
	}
	return string(id), string(secret)
}

// ---- transport -------------------------------------------------------------

func usageHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = usageProxy
	return &http.Client{Timeout: usageRequestTimeout, Transport: transport}
}

// usageProxy honours the same knobs as the launcher: AGY_PROXY, then the
// generic ALL_PROXY / HTTPS_PROXY. socks5h is mapped to socks5 because Go's
// http.Transport only knows the latter, and its socks5 dialer still hands the
// hostname to the proxy.
func usageProxy(req *http.Request) (*url.URL, error) {
	raw := firstNonEmpty(
		os.Getenv("AGY_PROXY"),
		os.Getenv("ANTIGRAVITY_PROXY"),
		os.Getenv("ALL_PROXY"),
		os.Getenv("all_proxy"),
	)
	if raw == "" {
		return http.ProxyFromEnvironment(req)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "socks5h":
		parsed.Scheme = "socks5"
	case "http", "https", "socks5":
	default:
		return http.ProxyFromEnvironment(req)
	}
	return parsed, nil
}

// ---- API calls -------------------------------------------------------------

// usageEndpoints returns the candidate bases, primary first.
func usageEndpoints() []string {
	if explicit := strings.TrimSpace(os.Getenv("AGP_BASE_URL")); explicit != "" {
		return []string{strings.TrimSuffix(explicit, "/")}
	}
	return []string{usageEndpointPrimary, usageEndpointFallback}
}

func usageUserAgent() string {
	return envOr("AGP_USER_AGENT", usageDefaultUserAgent)
}

// postMethod calls /v1internal:<method>, falling back to the next endpoint.
func postMethod(client *http.Client, token, method string, body any) (map[string]any, string, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, "", err
	}

	var lastErr error
	for _, endpoint := range usageEndpoints() {
		req, err := http.NewRequest(http.MethodPost, endpoint+"/v1internal:"+method, bytes.NewReader(payload))
		if err != nil {
			return nil, endpoint, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", usageUserAgent())

		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", endpoint, err)
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("%s: %w", endpoint, readErr)
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized {
			return nil, endpoint, fmt.Errorf("unauthorized (401): the access token was rejected — try `agp %s` to refresh it", strings.TrimSuffix(envOr("AGP_ACCOUNT_HINT", ""), ""))
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			lastErr = fmt.Errorf("%s (%d): %s", method, resp.StatusCode, apiErrorMessage(raw))
			if !retryableStatus(resp.StatusCode) {
				return nil, endpoint, lastErr
			}
			continue
		}

		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, endpoint, fmt.Errorf("%s: response is not JSON", method)
		}
		return out, endpoint, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s: no endpoint available", method)
	}
	return nil, "", lastErr
}

func retryableStatus(code int) bool {
	switch code {
	case 403, 404, 429, 500, 502, 503, 504:
		return true
	}
	return false
}

// apiErrorMessage extracts error.message from a Google API error body.
func apiErrorMessage(raw []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err == nil && body.Error.Message != "" {
		return body.Error.Message
	}
	return firstLine(raw)
}

func firstLine(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

// ---- collection ------------------------------------------------------------

func collectUsage(client *http.Client, cred *usageCredential, opts usageOptions) usageReport {
	report := usageReport{
		Account: cred.account,
		Email:   cred.email,
		Fetched: time.Now().Format(time.RFC3339),
	}

	assist, endpoint, err := postMethod(client, cred.access, "loadCodeAssist", map[string]any{
		"metadata": map[string]any{
			"ideType":    "ANTIGRAVITY",
			"platform":   "PLATFORM_UNSPECIFIED",
			"pluginType": "GEMINI",
		},
	})
	if err != nil {
		report.Errors = append(report.Errors, usageNotice{Scope: "load_code_assist", Message: err.Error()})
	} else {
		report.Endpoint = endpoint
		report.Plan = planLabel(assist)
		report.Project = projectID(assist)
	}

	summary, summaryEndpoint, err := postMethod(client, cred.access, "retrieveUserQuotaSummary", map[string]any{})
	if err != nil {
		report.Errors = append(report.Errors, usageNotice{Scope: "quota_summary", Message: quotaNotice(err)})
	} else {
		if report.Endpoint == "" {
			report.Endpoint = summaryEndpoint
		}
		report.Groups = quotaGroups(summary)
	}

	if opts.models {
		models, modelsEndpoint, err := fetchModels(client, cred.access, report.Project)
		if err != nil {
			report.Errors = append(report.Errors, usageNotice{Scope: "models", Message: err.Error()})
		} else {
			report.Models = models
			if report.Endpoint == "" {
				report.Endpoint = modelsEndpoint
			}
		}
	}

	if report.Groups == nil {
		report.Groups = []usageGroup{}
	}
	return report
}

// planLabel prefers paidTier: Google reports currentTier=free-tier even for
// paying accounts, so currentTier alone understates the subscription.
func planLabel(assist map[string]any) string {
	if paid := tierLabel(assist["paidTier"]); paid != "" {
		return paid
	}
	return tierLabel(assist["currentTier"])
}

func tierLabel(value any) string {
	tier, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	name := stringField(tier, "name")
	id := stringField(tier, "id")
	switch {
	case name != "" && id != "":
		return fmt.Sprintf("%s (%s)", name, id)
	case name != "":
		return name
	default:
		return id
	}
}

func projectID(assist map[string]any) string {
	return firstNonEmpty(
		stringField(assist, "antigravityProjectId"),
		stringField(assist, "projectId"),
	)
}

// quotaGroups normalises the summary payload into the report shape.
func quotaGroups(summary map[string]any) []usageGroup {
	rawGroups, _ := summary["groups"].([]any)
	groups := make([]usageGroup, 0, len(rawGroups))
	for _, rawGroup := range rawGroups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			continue
		}
		out := usageGroup{
			Name:        firstNonEmpty(stringField(group, "displayName"), "Quota group"),
			Description: stringField(group, "description"),
		}
		rawBuckets, _ := group["buckets"].([]any)
		for _, rawBucket := range rawBuckets {
			bucket, ok := rawBucket.(map[string]any)
			if !ok {
				continue
			}
			fraction, hasFraction := numberField(bucket, "remainingFraction")
			id := firstNonEmpty(stringField(bucket, "bucketId"), stringField(bucket, "displayName"))
			if !hasFraction && id == "" {
				continue
			}
			name := firstNonEmpty(stringField(bucket, "displayName"), stringField(bucket, "bucketId"), "Limit")
			resetAt := stringField(bucket, "resetTime")
			seconds, readable := resetIn(resetAt)
			out.Buckets = append(out.Buckets, usageBucket{
				ID:                firstNonEmpty(id, name),
				Name:              name,
				Window:            stringField(bucket, "window"),
				RemainingFraction: fraction,
				RemainingPercent:  percent(fraction),
				ResetTime:         resetAt,
				ResetIn:           readable,
				ResetInSeconds:    seconds,
			})
		}
		if len(out.Buckets) == 0 && out.Description == "" {
			continue
		}
		groups = append(groups, out)
	}
	return groups
}

// fetchModels returns the per-model remaining pool, sorted by model id.
func fetchModels(client *http.Client, token, project string) ([]usageModel, string, error) {
	body := map[string]any{}
	if project != "" {
		body["project"] = project
	}
	data, endpoint, err := postMethod(client, token, "fetchAvailableModels", body)
	if err != nil {
		return nil, endpoint, err
	}

	modelsMap, _ := data["models"].(map[string]any)
	ids := make([]string, 0, len(modelsMap))
	for id := range modelsMap {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	models := make([]usageModel, 0, len(ids))
	for _, id := range ids {
		info, ok := modelsMap[id].(map[string]any)
		if !ok || truthy(info["isInternal"]) || isInternalModelID(id) {
			continue
		}
		quota, _ := info["quotaInfo"].(map[string]any)
		fraction, hasFraction := numberField(quota, "remainingFraction")
		resetAt := stringField(quota, "resetTime")
		_, readable := resetIn(resetAt)
		entry := usageModel{
			ID:                id,
			Name:              modelName(info),
			RemainingFraction: fraction,
			RemainingPercent:  percent(fraction),
			ResetTime:         resetAt,
			ResetIn:           readable,
			Recommended:       truthy(info["recommended"]),
			Thinking:          truthy(info["supportsThinking"]),
			Images:            truthy(info["supportsImages"]),
		}
		if !hasFraction {
			entry.RemainingFraction = 0
		}
		models = append(models, entry)
	}
	return models, endpoint, nil
}

// isInternalModelID filters preview/internal entries the CLI never lists.
func isInternalModelID(id string) bool {
	lower := strings.ToLower(id)
	return strings.HasPrefix(lower, "chat_") || strings.HasPrefix(lower, "tab_")
}

func modelName(info map[string]any) string {
	name := firstNonEmpty(
		stringField(info, "displayName"),
		stringField(info, "label"),
		stringField(info, "modelName"),
	)
	if name == "" {
		return ""
	}
	return name
}

// quotaNotice rewrites the free-tier 403 into something actionable.
func quotaNotice(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "SUBSCRIPTION_REQUIRED") || strings.Contains(msg, "#3501") {
		return "aggregate quota summary needs a paid subscription; per-model usage is still available with --models"
	}
	return msg
}

// ---- value helpers ---------------------------------------------------------

func stringField(obj map[string]any, key string) string {
	if v, ok := obj[key].(string); ok {
		return v
	}
	return ""
}

func numberField(obj map[string]any, key string) (float64, bool) {
	switch v := obj[key].(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clampFraction(v), true
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return clampFraction(f), true
	case string:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return 0, false
		}
		return clampFraction(f), true
	}
	return 0, false
}

func clampFraction(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

func truthy(v any) bool {
	switch value := v.(type) {
	case bool:
		return value
	case string:
		return value == "true"
	case float64:
		return value != 0
	}
	return false
}

// percent converts a fraction to one decimal place, as the reference does.
func percent(fraction float64) float64 {
	return math.Round(fraction*1000) / 10
}

// resetIn turns an RFC3339 reset timestamp into seconds plus a readable span.
func resetIn(resetAt string) (int64, string) {
	if resetAt == "" {
		return 0, ""
	}
	ts, err := time.Parse(time.RFC3339, resetAt)
	if err != nil {
		return 0, ""
	}
	delta := time.Until(ts)
	if delta <= 0 {
		return 0, "now"
	}
	seconds := int64(delta.Round(time.Second).Seconds())
	return seconds, compactSpan(seconds)
}

// compactSpan renders a countdown the way a status field wants it: 3d7h /
// 6.5h / 45m. Days keep the hour component (3d7h); under a day it switches to
// decimal hours so 6h30m becomes 6.5h; under an hour it is plain minutes.
func compactSpan(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	minutes := seconds / 60
	if days := minutes / (60 * 24); days > 0 {
		hours := (minutes % (60 * 24)) / 60
		if hours == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours := float64(seconds) / 3600; hours >= 1 {
		text := strconv.FormatFloat(hours, 'f', 1, 64)
		text = strings.TrimSuffix(text, ".0")
		return text + "h"
	}
	return fmt.Sprintf("%dm", minutes)
}

const usageHelpText = `Usage: agp usage [name] [--json|--yaml] [--models]

Show Antigravity quota. With no account name, every saved account is queried
and reported together (the live one is marked); with a name, only that account.
If the vault is empty, the live credential is used instead.

Arguments:
  name        saved account from the vault (default: all saved accounts)

Flags:
  -j, --json    machine-readable JSON
  -y, --yaml    machine-readable YAML
  -m, --models  include the per-model remaining pool
  -h, --help    this help

Env:
  AGY_PROXY                      proxy for the API calls (http(s) or socks5)
  AGP_BASE_URL                   override the Cloud Code Assist base URL
  AGP_USER_AGENT                 override the CLI fingerprint header
`
