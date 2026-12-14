package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestValidName(t *testing.T) {
	for _, name := range []string{"acct", "acct-1", "a.b_c", "A1"} {
		if !validName(name) {
			t.Fatalf("expected %q to be valid", name)
		}
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", "a b", "a$b"} {
		if validName(name) {
			t.Fatalf("expected %q to be rejected", name)
		}
	}
}

func TestNormalizeCredentialPlainJSON(t *testing.T) {
	raw := []byte(`{"id_token_email":"a@example.com"}` + "\n")
	out, err := normalizeCredential(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := credEmail(out); got != "a@example.com" {
		t.Fatalf("email = %q", got)
	}
}

func TestNormalizeCredentialBase64Envelope(t *testing.T) {
	inner := `{"id_token_email":"b@example.com","token":{"expiry":"2030-01-01T00:00:00Z"}}`
	raw := []byte(base64.StdEncoding.EncodeToString([]byte(inner)))
	raw = append([]byte(base64Prefix), raw...)

	out, err := normalizeCredential(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := credEmail(out); got != "b@example.com" {
		t.Fatalf("email = %q", got)
	}
	if got := credExpiry(out); got != "2030-01-01T00:00:00Z" {
		t.Fatalf("expiry = %q", got)
	}
}

func TestNormalizeCredentialRejectsGarbage(t *testing.T) {
	if _, err := normalizeCredential([]byte("not json")); err == nil {
		t.Fatal("expected an error for non-JSON input")
	}
	if _, err := normalizeCredential([]byte("   ")); err == nil {
		t.Fatal("expected an error for empty input")
	}
}

func TestCredEmailMissingField(t *testing.T) {
	if got := credEmail([]byte(`{}`)); got != "?" {
		t.Fatalf("email = %q, want ?", got)
	}
	if got := credExpiry([]byte(`{}`)); got != "?" {
		t.Fatalf("expiry = %q, want ?", got)
	}
}

func TestStripWriterID(t *testing.T) {
	out, err := stripWriterID([]byte(`{"writer_id":"x","id_token_email":"c@example.com"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	if _, ok := doc["writer_id"]; ok {
		t.Fatal("writer_id was not removed")
	}
	if doc["id_token_email"] != "c@example.com" {
		t.Fatalf("id_token_email = %v", doc["id_token_email"])
	}
}

func TestWriteSecretIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault", "acct.token")
	if err := writeSecret(path, []byte(`{"a":1}`)); err != nil {
		t.Fatalf("writeSecret: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 600", perm)
	}
}
