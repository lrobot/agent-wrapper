// secret.go: resolve one API key through the user's secret wrapper.
//
// The store is a per-machine choice: a bash wrapper around fnox on macOS/Linux,
// a PowerShell wrapper around the same store on Windows (no reliable bash on
// Windows, and System32\bash.exe is WSL, which cannot read native paths).
//
// Contract: run the wrapper with `get <name>` and read the token from stdout.
package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// SecretResult is either a value or a short human-readable reason.
type SecretResult struct {
	Value  string
	Reason string
}

// secretExtensions lists the wrapper suffixes to look for, most preferred first.
// Windows prefers .ps1 because bash is unreliable there.
func secretExtensions() []string {
	if runtime.GOOS == "windows" {
		return []string{".ps1", ".cmd", ".sh"}
	}
	return []string{".sh"}
}

// secretDirs is the search path for a wrapper.
func secretDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".ssh"), home)
	}
	return dirs
}

// ResolveSecretScript finds the wrapper to use, or "" when none exists.
func ResolveSecretScript() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_SECRET_SCRIPT")); v != "" {
		if fileExists(v) {
			return v
		}
		return ""
	}
	for _, dir := range secretDirs() {
		for _, ext := range secretExtensions() {
			candidate := filepath.Join(dir, "secret"+ext)
			if fileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// GetSecret runs the wrapper. A missing wrapper or non-zero exit yields a
// reason; stderr is never surfaced because it can name the secret.
func GetSecret(name string) SecretResult {
	if strings.TrimSpace(name) == "" {
		return SecretResult{Reason: "no secret_key_name set for this instance"}
	}
	script := ResolveSecretScript()
	if script == "" {
		return SecretResult{Reason: "no secret wrapper found (looked for secret.ps1/.cmd/.sh in ~/.local/bin, ~/.ssh, ~)"}
	}

	cmd := secretCommand(script, name)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return SecretResult{Reason: "secret " + name + " could not be read"}
	}
	value := strings.TrimSpace(stdout.String())
	if value == "" {
		return SecretResult{Reason: "secret " + name + " is empty"}
	}
	return SecretResult{Value: value}
}

// secretCommand builds the platform-appropriate invocation.
func secretCommand(script, name string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(script)) {
	case ".ps1":
		return exec.Command("powershell",
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, "get", name)
	case ".cmd", ".bat":
		shell := os.Getenv("ComSpec")
		if shell == "" {
			shell = "cmd.exe"
		}
		return exec.Command(shell, "/c", script, "get", name)
	default:
		return exec.Command(bashBinary(), script, "get", name)
	}
}

// bashBinary picks a usable bash. On Windows the System32 stub is skipped: it is
// the WSL launcher and cannot see native paths such as C:\Users\x\.ssh.
func bashBinary() string {
	if runtime.GOOS != "windows" {
		return "bash"
	}
	var candidates []string
	if git := findInPath("git"); git != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(filepath.Dir(git)), "bin", "bash.exe"))
	}
	candidates = append(candidates,
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
	)
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	system32 := strings.ToLower(filepath.Join(systemRoot, "System32"))
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if strings.HasPrefix(strings.ToLower(dir), system32) {
			continue
		}
		candidate := filepath.Join(dir, "bash.exe")
		if fileExists(candidate) {
			return candidate
		}
	}
	return "bash"
}

// findInPath looks up an executable, honouring PATHEXT on Windows.
func findInPath(name string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = strings.Split(os.Getenv("PATHEXT"), ";")
		if len(exts) == 0 || exts[0] == "" {
			exts = []string{".EXE", ".CMD", ".BAT", ".COM"}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			if fileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}
