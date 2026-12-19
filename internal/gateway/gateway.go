// Package gateway implements the keyless local LLM reverse proxy and metadata
// API backing agent_server.
package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/secret"
)

// Config configures a Gateway Server.
type Config struct {
	Version        string
	GlobalProxy    string
	AccessToken    string
	CORSOrigin     string
	DisableReload  bool
	StaticHandler  http.Handler
	LoadInstances  func() (*instances.InstanceSet, error)
	ResolveSecret  func(name string) secret.Result
	UpstreamClient func(proxyURL string) *http.Client
}

type secretEntry struct {
	value  string
	reason string
}

// Server serves /api/*, /proxy/*, and optional embedded static UI files.
type Server struct {
	cfg Config

	mu          sync.RWMutex
	set         *instances.InstanceSet
	loadErr     string
	secretCache map[string]secretEntry
	clients     map[string]*http.Client
	mux         *http.ServeMux
}

// InstanceView is the redacted instance metadata returned by GET /api/instances.
type InstanceView struct {
	Name        string            `json:"name"`
	Type        string            `json:"type"`
	Wires       []string          `json:"wires"`
	PrimaryWire string            `json:"primary_wire,omitempty"`
	AuthModes   map[string]string `json:"auth_modes"`
	Models      []string          `json:"models,omitempty"`
	HasSecret   bool              `json:"has_secret"`
	SecretError string            `json:"secret_error,omitempty"`
	HasProxy    bool              `json:"has_proxy"`
}

// BrokenInstanceView describes an instance that failed validation.
type BrokenInstanceView struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// InstancesResponse is the payload of GET /api/instances.
type InstancesResponse struct {
	Count     int                  `json:"count"`
	Instances []InstanceView       `json:"instances"`
	Broken    []BrokenInstanceView `json:"broken,omitempty"`
	LoadError string               `json:"load_error,omitempty"`
}

// NewServer builds a Server and loads initial instance configuration.
func NewServer(cfg Config) *Server {
	if cfg.CORSOrigin == "" {
		cfg.CORSOrigin = "*"
	}
	if cfg.LoadInstances == nil {
		cfg.LoadInstances = defaultLoadInstances
	}
	if cfg.ResolveSecret == nil {
		cfg.ResolveSecret = secret.Get
	}
	s := &Server{
		cfg:         cfg,
		secretCache: make(map[string]secretEntry),
		clients:     make(map[string]*http.Client),
		mux:         http.NewServeMux(),
	}
	if cfg.UpstreamClient == nil {
		s.cfg.UpstreamClient = s.defaultHTTPClient
	}
	s.registerRoutes()
	_ = s.Reload()
	return s
}

func defaultLoadInstances() (*instances.InstanceSet, error) {
	types, _, err := instances.LoadProviderTypes()
	if err != nil {
		return nil, err
	}
	return instances.LoadAllInstances(types)
}

func (s *Server) defaultHTTPClient(proxyURL string) *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[proxyURL]; ok {
		return c
	}
	tr := &http.Transport{
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
	}
	if proxyURL != "" {
		if pu, err := url.Parse(proxyURL); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	c := &http.Client{Transport: tr}
	s.clients[proxyURL] = c
	return c
}

// Reload reloads provider-types.toml and ~/.agent_instances.toml and clears
// cached secrets.
func (s *Server) Reload() error {
	set, err := s.cfg.LoadInstances()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secretCache = make(map[string]secretEntry)
	if err != nil {
		s.loadErr = err.Error()
		if s.set == nil {
			s.set = &instances.InstanceSet{Enabled: map[string]*instances.Instance{}}
		}
		return err
	}
	s.set = set
	s.loadErr = ""
	return nil
}

// InstanceCount returns the number of currently loaded enabled instances.
func (s *Server) InstanceCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.set == nil {
		return 0
	}
	return len(s.set.Enabled)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.setCORSHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) setCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", s.cfg.CORSOrigin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, x-api-key, anthropic-version, anthropic-beta, OpenAI-Beta, X-Agent-Server-Token, X-Agent-Proxy-Mode")
	w.Header().Set("Access-Control-Expose-Headers", "X-Agent-Server-Upstream-TTFB-Ms, X-Agent-Server-Proxy-Mode, Content-Type")
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/api/health", s.handleHealth)
	s.mux.HandleFunc("/api/instances", s.requireAuth(s.handleListInstances))
	s.mux.HandleFunc("/api/reload", s.requireAuth(s.handleReload))
	s.mux.HandleFunc("/api/instances/", s.requireAuth(s.handleInstanceSubroute))
	s.mux.HandleFunc("/proxy/", s.requireAuth(s.handleProxy))
	if s.cfg.StaticHandler != nil {
		s.mux.Handle("/", s.cfg.StaticHandler)
	}
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AccessToken != "" {
			got := strings.TrimSpace(r.Header.Get("X-Agent-Server-Token"))
			if got == "" {
				auth := strings.TrimSpace(r.Header.Get("Authorization"))
				if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
					got = strings.TrimSpace(auth[7:])
				}
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.AccessToken)) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: invalid or missing access token"})
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	resp := map[string]any{
		"status":        "ok",
		"version":       s.cfg.Version,
		"auth_required": s.cfg.AccessToken != "",
	}
	if s.cfg.AccessToken == "" || s.checkToken(r) {
		resp["instance_count"] = s.InstanceCount()
		resp["has_global_proxy"] = s.cfg.GlobalProxy != ""
		resp["reload_enabled"] = !s.cfg.DisableReload
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) checkToken(r *http.Request) bool {
	if s.cfg.AccessToken == "" {
		return true
	}
	got := strings.TrimSpace(r.Header.Get("X-Agent-Server-Token"))
	if got == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.AccessToken)) == 1
}

func (s *Server) getSecret(keyName string) secretEntry {
	if strings.TrimSpace(keyName) == "" {
		return secretEntry{reason: "secret_key_name not set"}
	}
	s.mu.RLock()
	if ent, ok := s.secretCache[keyName]; ok {
		s.mu.RUnlock()
		return ent
	}
	s.mu.RUnlock()

	res := s.cfg.ResolveSecret(keyName)
	ent := secretEntry{value: res.Value, reason: res.Reason}
	if ent.value == "" && ent.reason == "" {
		ent.reason = "empty secret"
	}

	s.mu.Lock()
	s.secretCache[keyName] = ent
	s.mu.Unlock()
	return ent
}

func (s *Server) handleListInstances(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	s.mu.RLock()
	set := s.set
	loadErr := s.loadErr
	s.mu.RUnlock()

	resp := InstancesResponse{
		Instances: []InstanceView{},
		LoadError: loadErr,
	}
	if set == nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	names := make([]string, 0, len(set.Enabled))
	for n := range set.Enabled {
		names = append(names, n)
	}
	sort.Strings(names)

	// Resolve unique secrets concurrently so cold startup stays fast.
	uniqueKeys := map[string]struct{}{}
	for _, n := range names {
		if k := set.Enabled[n].SecretKeyName; k != "" {
			uniqueKeys[k] = struct{}{}
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for k := range uniqueKeys {
		wg.Add(1)
		sem <- struct{}{}
		go func(key string) {
			defer wg.Done()
			defer func() { <-sem }()
			_ = s.getSecret(key)
		}(k)
	}
	wg.Wait()

	for _, n := range names {
		inst := set.Enabled[n]
		wires := make([]string, 0, len(inst.Wires))
		authModes := make(map[string]string, len(inst.Wires))
		for _, wire := range inst.Wires {
			wires = append(wires, string(wire))
			if a := inst.WireAuth[wire]; a != "" {
				authModes[string(wire)] = a
			} else if wire == instances.WireAnthropic {
				authModes[string(wire)] = inst.Auth
			} else {
				authModes[string(wire)] = "bearer"
			}
		}
		models := make([]string, 0, len(inst.ModelRules))
		for _, m := range inst.ModelRules {
			models = append(models, m.ID)
		}
		sort.Strings(models)

		ent := s.getSecret(inst.SecretKeyName)
		view := InstanceView{
			Name:        inst.Name,
			Type:        inst.TypeName,
			Wires:       wires,
			PrimaryWire: string(inst.PrimaryWire),
			AuthModes:   authModes,
			Models:      models,
			HasSecret:   ent.value != "",
			HasProxy:    inst.DiscoveryProxy != "" || inst.UsageProxy != "" || s.cfg.GlobalProxy != "",
		}
		if ent.value == "" {
			view.SecretError = ent.reason
		}
		resp.Instances = append(resp.Instances, view)
	}
	resp.Count = len(resp.Instances)

	for _, b := range set.Broken {
		resp.Broken = append(resp.Broken, BrokenInstanceView{Name: b.Name, Reason: b.Reason})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.cfg.DisableReload {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "reload disabled"})
		return
	}
	if err := s.Reload(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "reloaded",
		"instance_count": s.InstanceCount(),
	})
}

func (s *Server) handleInstanceSubroute(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/instances/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 || parts[1] != "models" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	instName := parts[0]
	inst, ok := s.getInstance(instName)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("unknown instance %q", instName)})
		return
	}
	ent := s.getSecret(inst.SecretKeyName)
	if ent.value == "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "secret unavailable: " + ent.reason})
		return
	}

	target := inst.ModelsURL
	if target == "" {
		base := firstNonEmpty(inst.ChatWire, inst.ResponsesWire, inst.AnthropicWire)
		if base == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "instance has no models endpoint"})
			return
		}
		target = strings.TrimRight(base, "/") + "/models"
	}

	proxyMode := requestedProxyMode(r)
	proxyURL, usedMode := s.resolveProxy(inst, proxyMode, true)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	req.Header.Set("Authorization", "Bearer "+ent.value)
	req.Header.Set("x-api-key", ent.value)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := s.cfg.UpstreamClient(proxyURL).Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": redactSecret(err.Error(), ent.value)})
		return
	}
	defer resp.Body.Close()
	ttfbMs := time.Since(start).Milliseconds()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": redactSecret(err.Error(), ent.value)})
		return
	}
	w.Header().Set("X-Agent-Server-Upstream-TTFB-Ms", strconv.FormatInt(ttfbMs, 10))
	w.Header().Set("X-Agent-Server-Proxy-Mode", usedMode)

	if resp.StatusCode >= 400 {
		writeJSON(w, resp.StatusCode, map[string]string{
			"error": fmt.Sprintf("upstream HTTP %d: %s", resp.StatusCode, redactSecret(truncate(string(body), 500), ent.value)),
		})
		return
	}

	ids := parseModelIDs(body)
	writeJSON(w, http.StatusOK, map[string]any{
		"instance":   inst.Name,
		"models":     ids,
		"proxy_mode": usedMode,
		"ttfb_ms":    ttfbMs,
	})
}

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/proxy/")
	parts := strings.SplitN(trimmed, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "usage: /proxy/{instance}/{wire}/{subpath...}"})
		return
	}
	instName := parts[0]
	wire := instances.Wire(parts[1])
	subpath := ""
	if len(parts) == 3 {
		subpath = strings.TrimLeft(parts[2], "/")
	}

	inst, ok := s.getInstance(instName)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("unknown instance %q", instName)})
		return
	}

	targetURL, authMode, err := resolveProxyTarget(inst, wire, subpath, r.URL.RawQuery)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ent := s.getSecret(inst.SecretKeyName)
	if ent.value == "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "secret unavailable: " + ent.reason})
		return
	}

	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	copySafeRequestHeaders(outReq.Header, r.Header)
	if wire == instances.WireAnthropic {
		if outReq.Header.Get("anthropic-version") == "" {
			outReq.Header.Set("anthropic-version", "2023-06-01")
		}
		if authMode == "bearer" {
			outReq.Header.Set("Authorization", "Bearer "+ent.value)
		} else {
			outReq.Header.Set("x-api-key", ent.value)
		}
	} else {
		outReq.Header.Set("Authorization", "Bearer "+ent.value)
	}

	isModels := subpath == "models" || subpath == "v1/models"
	proxyURL, usedMode := s.resolveProxy(inst, requestedProxyMode(r), isModels)

	start := time.Now()
	resp, err := s.cfg.UpstreamClient(proxyURL).Do(outReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": redactSecret(err.Error(), ent.value)})
		return
	}
	defer resp.Body.Close()
	ttfbMs := time.Since(start).Milliseconds()

	copySafeResponseHeaders(w.Header(), resp.Header)
	w.Header().Set("X-Agent-Server-Upstream-TTFB-Ms", strconv.FormatInt(ttfbMs, 10))
	w.Header().Set("X-Agent-Server-Proxy-Mode", usedMode)

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		safeBody := redactSecret(string(errBody), ent.value)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, bytes.NewBufferString(safeBody))
		return
	}

	w.WriteHeader(resp.StatusCode)
	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

func resolveProxyTarget(inst *instances.Instance, wire instances.Wire, subpath, rawQuery string) (targetURL string, authMode string, err error) {
	var base string
	var defaultSub string
	switch wire {
	case instances.WireChat:
		base = inst.ChatWire
		defaultSub = "chat/completions"
		authMode = "bearer"
	case instances.WireResponses:
		base = inst.ResponsesWire
		defaultSub = "responses"
		authMode = "bearer"
	case instances.WireAnthropic:
		base = inst.AnthropicWire
		defaultSub = "v1/messages"
		if a := inst.WireAuth[instances.WireAnthropic]; a != "" {
			authMode = a
		} else {
			authMode = firstNonEmpty(inst.Auth, "x-api-key")
		}
	default:
		return "", "", fmt.Errorf("unsupported wire %q (expected chat, responses, or anthropic)", wire)
	}
	if base == "" {
		return "", "", fmt.Errorf("instance %q does not enable wire %q", inst.Name, wire)
	}
	if ov := inst.WireAuth[wire]; ov != "" {
		authMode = ov
	}

	if subpath == "" {
		subpath = defaultSub
	}
	if (subpath == "models" || subpath == "v1/models") && inst.ModelsURL != "" {
		targetURL = inst.ModelsURL
	} else {
		trimmedBase := strings.TrimRight(base, "/")
		if (strings.HasSuffix(trimmedBase, "/v1") || strings.HasSuffix(trimmedBase, "/api/v3")) && strings.HasPrefix(subpath, "v1/") {
			subpath = strings.TrimPrefix(subpath, "v1/")
		}
		targetURL = trimmedBase + "/" + subpath
	}
	if rawQuery != "" {
		if strings.Contains(targetURL, "?") {
			targetURL += "&" + rawQuery
		} else {
			targetURL += "?" + rawQuery
		}
	}
	return targetURL, authMode, nil
}

func (s *Server) getInstance(name string) (*instances.Instance, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.set == nil {
		return nil, false
	}
	inst, ok := s.set.Enabled[name]
	return inst, ok
}

func requestedProxyMode(r *http.Request) string {
	mode := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Agent-Proxy-Mode")))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("proxy")))
	}
	switch mode {
	case "direct", "global", "auto":
		return mode
	default:
		return "auto"
	}
}

func (s *Server) resolveProxy(inst *instances.Instance, mode string, forModels bool) (proxyURL string, usedMode string) {
	switch mode {
	case "direct":
		return "", "direct"
	case "global":
		if s.cfg.GlobalProxy != "" {
			return s.cfg.GlobalProxy, "global"
		}
		return "", "direct"
	default: // auto
		if forModels {
			if inst.DiscoveryProxy != "" {
				return inst.DiscoveryProxy, "instance"
			}
			if s.cfg.GlobalProxy != "" {
				return s.cfg.GlobalProxy, "global"
			}
			return "", "direct"
		}
		if s.cfg.GlobalProxy != "" {
			return s.cfg.GlobalProxy, "global"
		}
		if inst.UsageProxy != "" {
			return inst.UsageProxy, "instance"
		}
		if inst.DiscoveryProxy != "" {
			return inst.DiscoveryProxy, "instance"
		}
		return "", "direct"
	}
}

func parseModelIDs(body []byte) []string {
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		id := strings.TrimPrefix(strings.TrimSpace(m.ID), "models/")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
