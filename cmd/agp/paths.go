package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// State that should stay shared across isolated homes so agents keep memory.
var sharedStateDirs = []string{"conversations", "brain", "annotations", "implicit", "presence"}

var sharedStateFiles = []string{
	"conversation_summaries.db",
	"history.jsonl",
	"jetbox_summaries_proto.pb",
}

const defaultStripVars = "CLOUD_CODE_URL AGY_LLM_GATEWAY_URL AGY_LLM_GATEWAY_PROXY_URL " +
	"AGY_ACP_CCPA_PROJECT GEMINI_API_KEY GOOGLE_API_KEY " +
	"GEMINI_DEFAULT_PROJECT GOOGLE_CLOUD_PROJECT"

// paths holds every location agp touches, resolved once per invocation.
type paths struct {
	vault   string // saved credentials: <vault>/<name>.token
	homes   string // isolated HOME per agent for -j
	cliDir  string // antigravity-cli state dir
	live    string // the one credential Antigravity reads
	backup  string // live credential captured before the first switch
	aisw    string // aisw data dir
	preSave string // live credential captured before --add wipes it
}

func resolvePaths() paths {
	vault := envOr("AGP_VAULT", homeJoin(".local", "share", "antigravity-accounts"))
	homes := envOr("AGP_HOMES", homeJoin(".local", "share", "antigravity-homes"))
	cliDir := homeJoin(".gemini", "antigravity-cli")
	return paths{
		vault:   vault,
		homes:   homes,
		cliDir:  cliDir,
		live:    filepath.Join(cliDir, "antigravity-oauth-token"),
		backup:  filepath.Join(vault, ".live-before-switch.token"),
		aisw:    envOr("AISW_HOME", homeDir(".aisw")),
		preSave: filepath.Join(vault, ".pre-add.token"),
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func homeDir(elem ...string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(elem...)
	}
	return filepath.Join(append([]string{home}, elem...)...)
}

func homeJoin(elem ...string) string {
	return homeDir(elem...)
}

// stripList returns the ambient variables cleared before every launch.
func stripList() []string {
	raw := envOr("AGP_STRIP_VARS", defaultStripVars)
	return strings.Fields(raw)
}

// agBinary locates the Antigravity CLI on PATH.
func agBinary() (string, error) {
	for _, name := range []string{"antigravity", "agy"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errAntigravityMissing
}

func noRun() bool { return os.Getenv("AGP_NO_RUN") == "1" }

// displayPath shortens $HOME to ~ for status output.
func displayPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// platformName matches the naming used in the shell version.
func platformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "linux":
		return "linux"
	case "windows":
		return "windows"
	default:
		return "other"
	}
}
