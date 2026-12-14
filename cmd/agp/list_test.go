package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func testToken(email, expiry, secret string) []byte {
	return []byte(`{"id_token_email":"` + email + `","access_token":"` + secret + `","token":{"expiry":"` + expiry + `"}}`)
}

func setupListFixture(t *testing.T) paths {
	t.Helper()
	root := t.TempDir()
	vault := filepath.Join(root, "vault")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("AGP_VAULT", vault)
	p := resolvePaths()
	if err := writeSecret(p.live, testToken("active@example.com", "2030-02-01T00:00:00Z", "live-secret")); err != nil {
		t.Fatal(err)
	}
	accounts := []struct {
		name, email, secret string
	}{
		{"work", "active@example.com", "live-secret"},
		{"personal", "other@example.com", "other-secret"},
	}
	for _, account := range accounts {
		path := filepath.Join(vault, account.name+".token")
		if err := writeSecret(path, testToken(account.email, "2030-02-01T00:00:00Z", account.secret)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeSecret(filepath.Join(vault, ".live-before-switch.token"), testToken("backup@example.com", "", "backup-secret")); err != nil {
		t.Fatal(err)
	}
	return p
}

func captureOutput(t *testing.T, f func() int) (string, int) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	code := f()
	w.Close()
	os.Stdout = old
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func captureError(t *testing.T, f func() int) (string, int) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	code := f()
	w.Close()
	os.Stderr = old
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func TestListJSON(t *testing.T) {
	p := setupListFixture(t)
	out, code := captureOutput(t, func() int { return cmdList(true) })
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	var report listReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if report.Current.Email != "active@example.com" {
		t.Errorf("current email = %q", report.Current.Email)
	}
	if len(report.Accounts) != 2 {
		t.Fatalf("accounts = %d, want 2", len(report.Accounts))
	}
	if report.Accounts[0].Name != "personal" || report.Accounts[1].Name != "work" {
		t.Errorf("accounts are not sorted by name: %+v", report.Accounts)
	}
	if report.Accounts[1].Email != "active@example.com" || !report.Accounts[1].Active {
		t.Errorf("active account not matched by credential: %+v", report.Accounts[1])
	}
	if report.Accounts[0].Active {
		t.Error("inactive account marked active")
	}
	if report.Accounts[0].Expiry != "2030-02-01T00:00:00Z" {
		t.Errorf("expiry = %q", report.Accounts[0].Expiry)
	}
	for _, forbidden := range []string{"access_token", "secret", "backup@example.com", p.vault, p.live} {
		if containsJSON(out, forbidden) {
			t.Errorf("JSON output leaked %q", forbidden)
		}
	}
}

func TestListFlagOrder(t *testing.T) {
	for _, args := range [][]string{{"-l", "--json"}, {"--list", "--json"}, {"--json", "--list"}} {
		if args[0] == "--json" {
			args = append([]string{args[1], "--json"}, args[2:]...)
		}
		opts, err := parseListArgs(args[1:])
		if err != nil || !opts.json {
			t.Errorf("parseListArgs(%v) = %+v, %v", args, opts, err)
		}
	}
}

func TestListRejectsUnexpectedArgument(t *testing.T) {
	if _, err := parseListArgs([]string{"--json", "work"}); err == nil {
		t.Fatal("expected an error for an unexpected argument")
	}
}

func TestRunListRejectsUnexpectedArgument(t *testing.T) {
	_, code := captureError(t, func() int { return run([]string{"--list", "--json", "work"}) })
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

func TestListUnreadableCredentialReturnsError(t *testing.T) {
	p := setupListFixture(t)
	if err := os.WriteFile(filepath.Join(p.vault, "broken.token"), []byte("not JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := collectAccountList(p)
	if err == nil {
		t.Fatal("invalid credential metadata must fail instead of becoming a usable account")
	}
}

func containsJSON(out, fragment string) bool {
	var value any
	if json.Unmarshal([]byte(out), &value) != nil {
		return false
	}
	return containsJSONValue(value, fragment)
}

func containsJSONValue(value any, fragment string) bool {
	switch v := value.(type) {
	case string:
		return v == fragment
	case map[string]any:
		for key, item := range v {
			if key == fragment || containsJSONValue(item, fragment) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if containsJSONValue(item, fragment) {
				return true
			}
		}
	}
	return false
}
