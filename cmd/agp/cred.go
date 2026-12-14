package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	errAntigravityMissing = errors.New("antigravity not found on PATH (mise install antigravity-cli)")
	errNoCredential       = errors.New("no credential to save (log in first, or: agp -a <name>)")
	errNoOSStoreCred      = errors.New("no credential in OS store")
	errInvalidName        = errors.New("invalid name: %s")
)

// credential is the subset of the Antigravity token agp reads. The file holds
// more fields; they are preserved verbatim because agp copies bytes, never
// re-serialises.
type credential struct {
	IDTokenEmail string `json:"id_token_email"`
	Token        struct {
		Expiry string `json:"expiry"`
	} `json:"token"`
}

// base64Prefix marks a keyring value stored as base64 inside the secret.
const base64Prefix = "go-keyring-base64:"

// normalizeCredential strips the keyring base64 envelope, if present.
func normalizeCredential(raw []byte) ([]byte, error) {
	data := bytes.TrimSpace(raw)
	if len(data) == 0 {
		return nil, errNoCredential
	}
	if bytes.HasPrefix(data, []byte(base64Prefix)) {
		payload := data[len(base64Prefix):]
		decoded, err := base64.StdEncoding.DecodeString(string(payload))
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(string(payload))
			if err != nil {
				return nil, fmt.Errorf("decode keyring credential: %w", err)
			}
		}
		data = bytes.TrimSpace(decoded)
	}
	if !json.Valid(data) {
		return nil, errors.New("credential is not valid JSON")
	}
	return data, nil
}

// readLive returns the credential Antigravity currently uses: the token file
// when it exists, otherwise the OS store.
func readLive(p paths) ([]byte, error) {
	if data, err := os.ReadFile(p.live); err == nil {
		if len(bytes.TrimSpace(data)) > 0 {
			return data, nil
		}
	}
	raw, err := readOSStore()
	if err != nil {
		return nil, err
	}
	return normalizeCredential(raw)
}

// readOSStore shells out to the platform credential store. agp never needs it
// on Windows because the token file is authoritative there, but the command
// exists so `--import` reports a clear error instead of failing silently.
func readOSStore() ([]byte, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("security", "find-generic-password", "-s", "gemini", "-a", "antigravity", "-w")
	case "linux":
		if _, err := exec.LookPath("secret-tool"); err != nil {
			return nil, errors.New("secret-tool not found (install libsecret-tools)")
		}
		cmd = exec.Command("secret-tool", "lookup", "service", "gemini", "account", "antigravity")
	default:
		return nil, fmt.Errorf("OS credential store import is not supported on %s", runtime.GOOS)
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, errNoOSStoreCred
	}
	return out, nil
}

// credEmail returns the account email encoded in a token file, or "?".
func credEmail(data []byte) string {
	var c credential
	if err := json.Unmarshal(data, &c); err != nil || c.IDTokenEmail == "" {
		return "?"
	}
	return c.IDTokenEmail
}

// credExpiry returns the token expiry, or "?".
func credExpiry(data []byte) string {
	var c credential
	if err := json.Unmarshal(data, &c); err != nil || c.Token.Expiry == "" {
		return "?"
	}
	return c.Token.Expiry
}

// validName guards vault file names against path traversal and shell noise.
func validName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// writeSecret writes a credential file readable only by the owner. Mode 0600
// is applied on every platform; Windows ignores it and inherits the parent
// ACL, which is why the vault directory stays inside the user profile.
func writeSecret(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp.*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// copySecret duplicates a credential file without changing its content.
func copySecret(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeSecret(dst, data)
}

// ensureVault creates the vault with owner-only permissions.
func ensureVault(p paths) error {
	if err := os.MkdirAll(p.vault, 0o700); err != nil {
		return err
	}
	return os.Chmod(p.vault, 0o700)
}

// stripWriterID removes the keyring writer marker that aisw leaves behind.
func stripWriterID(data []byte) ([]byte, error) {
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	delete(doc, "writer_id")
	return json.Marshal(doc)
}

// isAISWProfile reports whether a directory looks like an aisw profile.
func isAISWProfile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// normalizeName returns a vault name that is safe to use as a file stem.
func normalizeName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if !validName(trimmed) {
		return "", fmt.Errorf(errInvalidName.Error(), name)
	}
	return trimmed, nil
}
