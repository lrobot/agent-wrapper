package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// version is overridden at build time:
//
//	go build -ldflags "-X main.version=1.2.3"
var version = "dev"

const usageText = `agp - switch the Antigravity Google account, keeping one shared HOME.

Works on Linux, macOS and Windows. Conversations, memory, brain, settings and
history stay exactly where they are; only the credential is swapped, because
the token is a single account object and nothing else in the state dir is
account-scoped.

TOKEN STORAGE
  agp always runs Antigravity with AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1, so the
  credential is read from, and written to, a plain file:
    ~/.gemini/antigravity-cli/antigravity-oauth-token
  That bypasses the OS keyring entirely on every platform.

  This matters for concurrency. The macOS Keychain entry and the Linux Secret
  Service entry are GLOBAL and single-valued (service=gemini
  account=antigravity), so two agents using the keyring overwrite each other
  and one silently picks up the other's account. With the file backend plus a
  per-agent HOME, accounts are isolated.

MODES
  agp <name>        SHARED home. Switch the one live credential, run. Memory and
                    history are shared with every other normal-mode invocation.
                    One account at a time per home (the token file is single).
  agp -j <name>     CONCURRENT. Each name gets its own HOME under the profile
                    root, so several accounts can run at the same time. Memory
                    dirs (conversations, brain, ...) are symlinked back into the
                    shared home, so you keep history while running in parallel.

Usage:
  agp                       show current account + vault
  agp <name> [args...]      switch to <name> in the shared home, then run
  agp switch <name>         switch to <name> without launching Antigravity
  agp -j <name> [args...]   run <name> in its own isolated home (concurrent-safe)
  agp -s, --save <name>     save the CURRENT live credential as <name>
  agp -l, --list [--json]
                            list saved accounts (--json for machine-readable output)
  agp -a, --add <name>      login a NEW account interactively, save as <name>
  agp -i, --import <name>   import current OS-store credential (keychain/secret-service)
  agp --from-aisw           import every profile from an aisw install
  agp -r, --restore         restore the credential live before the first switch
  agp -w, --wipe <name>     delete a saved account
  agp statusline            render the CLI status line from JSON on stdin
  agp usage [name] [--json|--yaml] [--models]
                            show quota: all saved accounts, or just one
  agp -h, --help            this help
  agp --version             print the agp version

Env:
  AGP_VAULT   vault dir (default ~/.local/share/antigravity-accounts)
  AGP_HOMES   per-agent home root for -j (default ~/.local/share/antigravity-homes)
  AGY_PROXY   proxy for run/login, e.g. socks5h://host:7890
  AGP_NO_RUN  set to 1 to switch only, without launching antigravity
  AISW_HOME   aisw data dir (default ~/.aisw)

ANTIGRAVITY LAUNCH
  agp always runs antigravity with:
    --dangerously-skip-permissions       skip Antigravity permission prompts
    AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1   read/write the token file, never the keyring
  and clears ambient vars that would override the credential or endpoint:
    CLOUD_CODE_URL AGY_LLM_GATEWAY_URL AGY_LLM_GATEWAY_PROXY_URL
    AGY_ACP_CCPA_PROJECT GEMINI_API_KEY GOOGLE_API_KEY
    GEMINI_DEFAULT_PROJECT GOOGLE_CLOUD_PROJECT
  Override the strip list with AGP_STRIP_VARS (space separated).
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		return cmdStatus()
	}

	if args[0] == "--json" && len(args) > 1 && (args[1] == "--list" || args[1] == "-l") {
		args = append([]string{args[1], "--json"}, args[2:]...)
	}

	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(usageText)
		return 0
	case "--version", "-V", "version":
		fmt.Printf("agp %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	case "-l", "--list":
		opts, err := parseListArgs(args[1:])
		if err != nil {
			return fail(err)
		}
		return cmdList(opts.json)
	case "-s", "--save":
		name, err := requireName(args, "--save")
		if err != nil {
			return fail(err)
		}
		return must(saveCurrent(name))
	case "-i", "--import":
		name, err := requireName(args, "--import")
		if err != nil {
			return fail(err)
		}
		return must(importOSStore(name))
	case "-w", "--wipe":
		name, err := requireName(args, "--wipe")
		if err != nil {
			return fail(err)
		}
		return must(wipe(name))
	case "-r", "--restore":
		return must(restoreLive())
	case "statusline":
		return runStatusLine()
	case "usage":
		return runUsage(args[1:])
	case "--from-aisw":
		return must(importAISW())
	case "-a", "--add":
		name, err := requireName(args, "--add")
		if err != nil {
			return fail(err)
		}
		return must(addAccount(name, dropSeparator(args[2:])))
	case "switch":
		name, err := requireName(args, "switch")
		if err != nil {
			return fail(err)
		}
		return must(switchOnly(name))
	case "-j", "--join":
		name, err := requireName(args, "--join")
		if err != nil {
			return fail(err)
		}
		return must(runIsolated(name, dropSeparator(args[2:])))
	case "--":
		args = args[1:]
		if len(args) == 0 {
			return cmdStatus()
		}
	}

	// Default: agp <name> [--] [args...]
	name := args[0]
	return must(switchTo(name, dropSeparator(args[1:]), false))
}

// requireName extracts the mandatory account name that follows a flag.
func requireName(args []string, flag string) (string, error) {
	if len(args) < 2 || args[1] == "" {
		return "", fmt.Errorf("name required for %s", flag)
	}
	return args[1], nil
}

// dropSeparator removes a leading "--" so it is not forwarded to antigravity.
func dropSeparator(args []string) []string {
	if len(args) > 0 && args[0] == "--" {
		return args[1:]
	}
	return args
}

// must maps an error to the process exit code, printing it in agp's format.
func must(err error) int {
	if err == nil {
		return 0
	}
	return fail(err)
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "agp: %s\n", strings.TrimSpace(err.Error()))
	return 1
}
