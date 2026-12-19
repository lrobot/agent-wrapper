package gateway

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/secret"
)

func newTestServer(t *testing.T, upstreamURL string, token string) *Server {
	t.Helper()
	return NewServer(Config{
		Version:     "test",
		AccessToken: token,
		LoadInstances: func() (*instances.InstanceSet, error) {
			return &instances.InstanceSet{
				Enabled: map[string]*instances.Instance{
					"demo": {
						Name:          "demo",
						TypeName:      "multi",
						BaseURL:       upstreamURL,
						SecretKeyName: "demo_key",
						Wires:         []instances.Wire{instances.WireAnthropic, instances.WireChat, instances.WireResponses},
						AnthropicWire: upstreamURL + "/anthropic",
						ChatWire:      upstreamURL + "/v1",
						ResponsesWire: upstreamURL + "/v1",
						ModelsURL:     upstreamURL + "/v1/models",
						Auth:          "x-api-key",
						WireAuth: map[instances.Wire]string{
							instances.WireAnthropic: "x-api-key",
							instances.WireChat:      "bearer",
							instances.WireResponses: "bearer",
						},
						ModelRules: []instances.ModelEntry{{ID: "demo-model-1"}},
					},
					"broken_key": {
						Name:          "broken_key",
						TypeName:      "multi",
						BaseURL:       upstreamURL,
						SecretKeyName: "missing_key",
						Wires:         []instances.Wire{instances.WireChat},
						ChatWire:      upstreamURL + "/v1",
						WireAuth:      map[instances.Wire]string{instances.WireChat: "bearer"},
					},
				},
			}, nil
		},
		ResolveSecret: func(name string) secret.Result {
			if name == "demo_key" {
				return secret.Result{Value: "sk-real-secret-12345"}
			}
			return secret.Result{Reason: "secret not found"}
		},
	})
}

func TestListInstancesHidesSecret(t *testing.T) {
	srv := newTestServer(t, "http://127.0.0.1:1", "")
	req := httptest.NewRequest(http.MethodGet, "/api/instances", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "sk-real-secret-12345") {
		t.Fatalf("API key leaked in /api/instances: %s", raw)
	}
	var resp InstancesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Count != 2 {
		t.Fatalf("count = %d, want 2", resp.Count)
	}
	if !resp.Instances[1].HasSecret {
		t.Errorf("demo should have has_secret=true")
	}
	if resp.Instances[0].HasSecret || resp.Instances[0].SecretError == "" {
		t.Errorf("broken_key should report missing secret: %+v", resp.Instances[0])
	}
}

func TestProxyChatAndAnthropicInjectsKeyAndDedupsV1(t *testing.T) {
	var gotPath, gotAuth, gotAPIKey, gotVersion string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := newTestServer(t, upstream.URL, "")

	// Chat with redundant /v1 prefix and forged client Authorization.
	req := httptest.NewRequest(http.MethodPost, "/proxy/demo/chat/v1/chat/completions", strings.NewReader(`{"model":"demo-model-1"}`))
	req.Header.Set("Authorization", "Bearer sk-fake-client")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("chat path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer sk-real-secret-12345" {
		t.Errorf("chat auth = %q", gotAuth)
	}
	if gotAPIKey != "" {
		t.Errorf("chat should not leak x-api-key, got %q", gotAPIKey)
	}

	// Anthropic default subpath and x-api-key auth.
	gotAuth, gotAPIKey, gotVersion = "", "", ""
	req2 := httptest.NewRequest(http.MethodPost, "/proxy/demo/anthropic", strings.NewReader(`{"model":"demo-model-1"}`))
	req2.Header.Set("x-api-key", "fake")
	req2.Header.Set("Authorization", "Bearer fake")
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("anthropic status = %d, body = %s", rec2.Code, rec2.Body.String())
	}
	if gotPath != "/anthropic/v1/messages" {
		t.Errorf("anthropic path = %q, want /anthropic/v1/messages", gotPath)
	}
	if gotAPIKey != "sk-real-secret-12345" || gotAuth != "" {
		t.Errorf("anthropic headers apiKey=%q auth=%q", gotAPIKey, gotAuth)
	}
	if gotVersion != "2023-06-01" {
		t.Errorf("anthropic-version = %q", gotVersion)
	}
	if rec2.Header().Get("X-Agent-Server-Upstream-TTFB-Ms") == "" {
		t.Errorf("missing TTFB header")
	}
}

func TestProxyRedactsSecretInUpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key sk-real-secret-12345"}`))
	}))
	defer upstream.Close()

	srv := newTestServer(t, upstream.URL, "")
	req := httptest.NewRequest(http.MethodPost, "/proxy/demo/chat", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "sk-real-secret-12345") {
		t.Fatalf("secret leaked in error body: %s", rec.Body.String())
	}
}

func TestProxySSEStreamsWithoutBuffering(t *testing.T) {
	releaseSecond := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte("data: first\n\n"))
		flusher.Flush()
		<-releaseSecond
		_, _ = w.Write([]byte("data: second\n\n"))
		flusher.Flush()
	}))
	defer upstream.Close()

	srv := newTestServer(t, upstream.URL, "")
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/proxy/demo/chat/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	lineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		if sc.Scan() {
			lineCh <- sc.Text()
		}
	}()

	select {
	case line := <-lineCh:
		if line != "data: first" {
			t.Errorf("first line = %q, want data: first", line)
		}
	case <-time.After(2 * time.Second):
		close(releaseSecond)
		t.Fatal("timed out waiting for first SSE chunk before upstream completed")
	}
	close(releaseSecond)
	_, _ = io.ReadAll(resp.Body)
}

func TestAccessTokenAndCORS(t *testing.T) {
	srv := newTestServer(t, "http://127.0.0.1:1", "topsecret")

	// Preflight bypasses auth.
	pre := httptest.NewRequest(http.MethodOptions, "/proxy/demo/chat", nil)
	preRec := httptest.NewRecorder()
	srv.ServeHTTP(preRec, pre)
	if preRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", preRec.Code)
	}
	if preRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("missing CORS header")
	}

	// Missing token -> 401.
	req := httptest.NewRequest(http.MethodGet, "/api/instances", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", rec.Code)
	}

	// Valid header token -> 200.
	req2 := httptest.NewRequest(http.MethodGet, "/api/instances", nil)
	req2.Header.Set("X-Agent-Server-Token", "topsecret")
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("auth status = %d, want 200", rec2.Code)
	}
}
