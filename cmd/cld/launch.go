// cld's launch layer: build the child environment and exec the real claude
// binary.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lrobot/cld/internal/execx"
	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/paths"
)

// modelVars are the Claude Code env slots cld manages. Order matters only for
// presentation; every slot is optional except ANTHROPIC_MODEL.
var modelVars = []string{
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_FABLE_MODEL",
	"CLAUDE_CODE_SUBAGENT_MODEL",
}

// BuildEnv returns a copy of the process environment with the given overrides
// applied. A nil pointer means "ensure this name is absent", not "leave it":
// an ambient ANTHROPIC_API_KEY from a shell export or ~/.claude/settings.json
// would otherwise leak into the child and make claude warn about both auth
// variables being set.
func BuildEnv(overrides map[string]*string) []string {
	env := os.Environ()
	upper := map[string]int{}
	for i, entry := range env {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			upper[strings.ToUpper(entry[:idx])] = i
		}
	}

	// Names to manage, so a case-insensitive duplicate cannot survive on Windows.
	managed := map[string]bool{}
	for name := range overrides {
		managed[strings.ToUpper(name)] = true
	}

	out := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			out = append(out, entry)
			continue
		}
		if managed[strings.ToUpper(entry[:idx])] {
			continue
		}
		out = append(out, entry)
	}
	for name, value := range overrides {
		if value == nil {
			continue
		}
		out = append(out, name+"="+*value)
	}
	return out
}

// ResolveClaudeBinary finds the real claude executable. It only resolves a path;
// turning that path into a proxy-proof name is MirrorClaudeBinary's job (mirror.go).
//
// A plain PATH scan is not enough on Windows or under mise: the shims directory
// holds a generic dispatcher that decides what to run by its own filename, so
// launching a renamed copy does not work. `mise which claude` resolves to the
// real binary regardless of PATH order.
func ResolveClaudeBinary() (string, error) {
	if v := strings.TrimSpace(os.Getenv("CLD_CLAUDE_BIN")); v != "" {
		if paths.FileExists(v) {
			return v, nil
		}
		return "", fmt.Errorf("CLD_CLAUDE_BIN points at a missing file: %s", v)
	}

	if mise := paths.FindInPath("mise"); mise != "" {
		cmd := exec.Command(mise, "which", "claude")
		cmd.Stderr = nil
		if out, err := cmd.Output(); err == nil {
			candidate := strings.TrimSpace(string(out))
			if candidate != "" && paths.FileExists(candidate) {
				return candidate, nil
			}
		}
	}

	if found := paths.FindInPath("claude"); found != "" {
		return found, nil
	}
	return "", errors.New("claude binary not found; install Claude Code or set CLD_CLAUDE_BIN")
}

// ClaudeConfigDir is where Claude Code keeps settings.
func ClaudeConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".claude"
	}
	return filepath.Join(home, ".claude")
}

// Launch replaces the current process image on Unix and waits on Windows, where
// exec has no direct equivalent.
func Launch(bin string, args []string, env []string) error {
	if runtime.GOOS != "windows" {
		return execx.SyscallExec(bin, args, env)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// InstanceEnv builds the environment for a selected instance.
//
// Exactly one of ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY is set and the other
// is explicitly cleared: claude warns if it inherits both.
func InstanceEnv(inst *instances.Instance, apiKey, baseURL string) map[string]*string {
	env := map[string]*string{
		"ANTHROPIC_BASE_URL":             strPtr(baseURL),
		"ANTHROPIC_AUTH_TOKEN":           nil,
		"ANTHROPIC_API_KEY":              nil,
		"CLAUDE_CONFIG_DIR":              strPtr(ClaudeConfigDir()),
		"CLAUDE_CODE_ATTRIBUTION_HEADER": strPtr("0"),
		"CLAUDE_CODE_AUTO_MODE_SERVER":   strPtr("0"),
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": nil,
		"ANTHROPIC_SMALL_FAST_MODEL":     nil,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  nil,
		"ANTHROPIC_DEFAULT_SONNET_MODEL": nil,
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   nil,
		"ANTHROPIC_DEFAULT_FABLE_MODEL":  nil,
		"CLAUDE_CODE_SUBAGENT_MODEL":     nil,
		"ANTHROPIC_MODEL":                nil,
	}
	if inst.Auth == "bearer" {
		env["ANTHROPIC_AUTH_TOKEN"] = strPtr(apiKey)
	} else {
		env["ANTHROPIC_API_KEY"] = strPtr(apiKey)
	}
	return env
}

// OfficialEnv clears every cld-managed variable for the default (official) mode.
func OfficialEnv() map[string]*string {
	env := map[string]*string{
		"ANTHROPIC_API_KEY":              nil,
		"ANTHROPIC_AUTH_TOKEN":           nil,
		"ANTHROPIC_BASE_URL":             nil,
		"ANTHROPIC_MODEL":                nil,
		"ANTHROPIC_SMALL_FAST_MODEL":     nil,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  nil,
		"ANTHROPIC_DEFAULT_SONNET_MODEL": nil,
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   nil,
		"ANTHROPIC_DEFAULT_FABLE_MODEL":  nil,
		"CLAUDE_CODE_SUBAGENT_MODEL":     nil,
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": nil,
	}
	return env
}

func strPtr(s string) *string { return &s }
