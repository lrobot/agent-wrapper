package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/secret"
)

const defaultHTTPTimeout = 20 * time.Second

func doHTTP(ctx context.Context, method, rawURL string, headers map[string]string, proxyRaw string) ([]byte, error) {
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	transport := &http.Transport{}
	if proxyRaw != "" {
		pu, err := url.Parse(proxyRaw)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy %q: %w", proxyRaw, err)
		}
		transport.Proxy = http.ProxyURL(pu)
	}

	client := &http.Client{
		Timeout:   defaultHTTPTimeout,
		Transport: transport,
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		if msg != "" {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func resolveCredential(ctx context.Context, inst *instances.Instance) (string, error) {
	if inst.UsageTokenCmd != "" {
		raw, err := runTokenCmd(ctx, inst.UsageTokenCmd)
		if err != nil {
			return "", err
		}
		tok := parseAccessToken(raw)
		if tok == "" {
			return "", fmt.Errorf("usage_token_cmd returned empty token")
		}
		return tok, nil
	}
	if inst.SecretKeyName == "" {
		return "", fmt.Errorf("secret_key_name is required")
	}
	res := secret.Get(inst.SecretKeyName)
	if res.Value == "" {
		return "", fmt.Errorf("%s", res.Reason)
	}
	return res.Value, nil
}

func runTokenCmd(ctx context.Context, command string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("usage_token_cmd failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func parseAccessToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var cred struct {
		AccessToken   string `json:"access_token"`
		ClaudeAiOauth *struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal([]byte(trimmed), &cred); err == nil {
		if cred.AccessToken != "" {
			return cred.AccessToken
		}
		if cred.ClaudeAiOauth != nil && cred.ClaudeAiOauth.AccessToken != "" {
			return cred.ClaudeAiOauth.AccessToken
		}
	}
	return trimmed
}

func applyAuthHeader(headers map[string]string, authMode, token string) {
	switch strings.ToLower(strings.TrimSpace(authMode)) {
	case "raw":
		headers["Authorization"] = token
	case "x-api-key":
		headers["x-api-key"] = token
	default: // bearer
		headers["Authorization"] = "Bearer " + token
	}
}
