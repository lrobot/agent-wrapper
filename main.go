package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// version is injected at build time via -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const usage = `cld - run Claude Code against a configured gateway

Usage:
  cld                        official mode (api.anthropic.com)
  cld <instance> [args...]   run Claude Code through <instance>
  cld _instances             list instances active for the current profile
  cld <instance> _modelselect
                             pick models for an instance and save the choice
  cld completion <shell>     print completion for bash, zsh or pwsh
  cld --version              print version

Environment:
  PI_PROFILE              select the profile (default "default")
  AGENT_INSTANCES_CONFIG  override the instance file
  AGENT_PROVIDER_TYPES    override the provider types file
  CLD_CLAUDE_BIN          override the claude binary
  AGENT_SECRET_SCRIPT     override the secret wrapper
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}

func run(argv []string) error {
	if len(argv) > 0 {
		switch argv[0] {
		case "--version", "-v", "version":
			fmt.Printf("cld %s\n", version)
			return nil
		case "--help", "-h", "help":
			fmt.Print(usage)
			return nil
		case "completion":
			shell := ""
			if len(argv) > 1 {
				shell = argv[1]
			}
			return printCompletion(shell)
		}
	}

	instances, err := loadActiveInstances()
	if err != nil {
		// Official mode must keep working when config is broken or absent.
		if len(argv) > 0 && !isKnownInstanceFallback(argv[0]) {
			return runOfficial(argv)
		}
		return err
	}

	if len(argv) > 0 && argv[0] == "_instances" {
		names := make([]string, 0, len(instances))
		for name := range instances {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Println(name)
		}
		return nil
	}

	// A first argument matching an instance selects it; anything else passes
	// through to claude unchanged.
	if len(argv) > 0 {
		if inst, ok := instances[argv[0]]; ok {
			return runInstance(inst, argv[1:])
		}
	}
	return runOfficial(argv)
}

// isKnownInstanceFallback lets official mode proceed when config loading fails
// and the argument is clearly not an instance request.
func isKnownInstanceFallback(arg string) bool {
	return strings.HasPrefix(arg, "-")
}

func loadActiveInstances() (map[string]*Instance, error) {
	types, _, err := LoadProviderTypes()
	if err != nil {
		return nil, err
	}
	all, err := LoadInstances(types)
	if err != nil {
		return nil, err
	}
	profile := ActiveProfile()
	active := make(map[string]*Instance, len(all))
	for name, inst := range all {
		if inst.InProfile(profile) {
			active[name] = inst
		}
	}
	return active, nil
}

// runOfficial launches claude with every cld-managed variable cleared.
func runOfficial(argv []string) error {
	bin, err := ResolveClaudeBinary()
	if err != nil {
		return err
	}
	return Launch(bin, argv, BuildEnv(OfficialEnv()))
}

// runInstance launches claude pointed at one instance.
func runInstance(inst *Instance, argv []string) error {
	cfgPath := modelConfigPath(inst.Name)

	if len(argv) > 0 && argv[0] == "_modelselect" {
		return RunModelSelect(inst, cfgPath)
	}

	secret := GetSecret(inst.SecretKeyName)
	if secret.Value == "" {
		// Model selection still works without a key (it can use the static list),
		// but launching cannot proceed.
		if !fileExists(cfgPath) {
			fmt.Printf("No model config found for instance %q, running first-time setup...\n", inst.Name)
			if err := RunModelSelect(inst, cfgPath); err != nil {
				return err
			}
			secret = GetSecret(inst.SecretKeyName)
		}
		if secret.Value == "" {
			return fmt.Errorf("no API key for instance %q: %s", inst.Name, secret.Reason)
		}
	} else if !fileExists(cfgPath) {
		fmt.Printf("No model config found for instance %q, running first-time setup...\n", inst.Name)
		if err := RunModelSelect(inst, cfgPath); err != nil {
			return err
		}
	}

	cfg, err := LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Primary() == "" {
		return fmt.Errorf("ANTHROPIC_MODEL not set in %s; run: cld %s _modelselect", cfgPath, inst.Name)
	}

	env := InstanceEnv(inst, secret.Value, inst.AnthropicWire)
	for _, name := range modelVars {
		if value := cfg.Get(name); value != "" {
			env[name] = strPtr(value)
		}
	}

	// Claude assumes 200K for an unrecognized id, so hand it the real window.
	// >=1M is expressed with a [1m] suffix (a client-side selector claude strips
	// before the request); sub-1M uses CLAUDE_CODE_MAX_CONTEXT_TOKENS. Ids claude
	// resolves itself need neither.
	primary := cfg.Primary()
	env["ANTHROPIC_MODEL"] = strPtr(applyContextWindow(primary, cfg.Window(primary), env))

	bin, err := ResolveClaudeBinary()
	if err != nil {
		return err
	}

	reportInstance(inst, cfg, env)
	return Launch(bin, append([]string{"--dangerously-skip-permissions"}, argv...), BuildEnv(env))
}

// reportInstance prints what the next process will use, so a misconfiguration is
// visible before Claude starts.
func reportInstance(inst *Instance, cfg *ModelConfig, env map[string]*string) {
	fmt.Printf("instance: %s  type: %s\n", inst.Name, inst.TypeName)
	fmt.Printf("base_url: %s\n", inst.AnthropicWire)
	if inst.Auth == "bearer" {
		fmt.Println("auth: ANTHROPIC_AUTH_TOKEN (Bearer), ANTHROPIC_API_KEY cleared")
	} else {
		fmt.Println("auth: ANTHROPIC_API_KEY (x-api-key), ANTHROPIC_AUTH_TOKEN cleared")
	}
	fmt.Printf("models (from %s):\n", cfg.Path)
	for _, name := range modelVars {
		if v := cfg.Get(name); v != "" {
			fmt.Printf("  %s=%s\n", name, v)
		}
	}
	if v := env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"]; v != nil {
		fmt.Printf("context: CLAUDE_CODE_MAX_CONTEXT_TOKENS=%s\n", *v)
	} else if strings.HasSuffix(cfg.Primary(), "[1m]") {
		fmt.Println("context: 1M via [1m] suffix on ANTHROPIC_MODEL")
	}
}

// applyContextWindow encodes a model's window in the form claude understands and
// returns the id to use. It mutates `env` for the override case.
func applyContextWindow(id string, window int64, env map[string]*string) string {
	had1m := strings.HasSuffix(id, "[1m]")
	bare := strings.TrimSuffix(id, "[1m]")

	if window <= 0 {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = nil
		return id
	}
	if window >= 1_000_000 {
		// The suffix is client-side: claude strips it and sends the bare id.
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = nil
		return bare + "[1m]"
	}
	if had1m || isClaudeModelID(bare) {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = nil
		return id
	}
	env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strPtr(fmt.Sprintf("%d", window))
	return bare
}

// isClaudeModelID reports whether claude resolves the id from its own catalog,
// in which case a context override would be ignored anyway.
func isClaudeModelID(id string) bool {
	bare := strings.TrimSuffix(id, "[1m]")
	if strings.HasPrefix(bare, "claude-") {
		return true
	}
	return strings.Contains(bare, "claude-opus-") ||
		strings.Contains(bare, "claude-sonnet-") ||
		strings.Contains(bare, "claude-haiku-") ||
		strings.Contains(bare, "claude-fable-")
}

// isTerminal reports whether f is an interactive terminal. A character device
// whose mode has the CharDevice bit set is the portable approximation without
// pulling in a dependency.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// modelConfigPath is where a per-instance model selection is stored.
func modelConfigPath(instance string) string {
	dir := ""
	if dirs := binDirs(); len(dirs) > 0 {
		dir = dirs[0]
	}
	if dir == "" {
		dir = "."
	}
	return joinPath(dir, "cld."+instance+".toml")
}

func joinPath(dir, name string) string {
	if strings.HasSuffix(dir, string(os.PathSeparator)) {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}
