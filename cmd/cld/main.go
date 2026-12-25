package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/mirror"
	"github.com/lrobot/cld/internal/modelconfig"
	"github.com/lrobot/cld/internal/paths"
	"github.com/lrobot/cld/internal/secret"
)

// version is injected at build time via -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const usage = `cld - run Claude Code against a configured gateway

Usage:
  cld                        official mode (api.anthropic.com)
  cld <instance> [args...]   run Claude Code through <instance>
  cld --list                 list instances enabled for cld (cld_enable = true)
  cld <instance> _modelselect
                             pick models for an instance and save the choice
  cld completion <shell>     print completion for bash, zsh or pwsh
  cld --version              print version

Environment:
  AGENT_INSTANCES_CONFIG  override the instance file
  AGENT_PROVIDER_TYPES    override the provider types file
  CLD_CLAUDE_BIN          override the claude binary (no cldbin mirror)
  CLD_NO_MIRROR           set to skip the cldbin process-name mirror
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
		case "--list":
			return listInstances()
		}
	}

	set, err := loadInstances()
	if err != nil {
		// Official mode must keep working when config is broken or absent.
		if len(argv) > 0 && !isKnownInstanceFallback(argv[0]) {
			return runOfficial(argv)
		}
		return err
	}

	// A first argument matching an enabled instance selects it; anything else
	// passes through to claude unchanged.
	if len(argv) > 0 {
		if inst, ok := set.Enabled[argv[0]]; ok {
			return runInstance(inst, set.Defaults, argv[1:])
		}
		// A configured instance that is not enabled would otherwise fall through
		// to official mode, where claude ignores the stray positional argument
		// and talks to api.anthropic.com - the opposite of what was asked for.
		if reason, configured := unavailableReason(argv[0], set); configured {
			return fmt.Errorf("instance %q is not available to cld: %s", argv[0], reason)
		}
	}
	return runOfficial(argv)
}

// listInstances prints the instances cld may launch. Only enabled names go to
// stdout, one per line, so the output stays usable in a pipeline and in shell
// completion.
//
// Silence is the point for instances that never opted in: the instance file is
// shared with Pi, so most entries are expected to be invisible to cld and
// narrating each one would bury the real problems. An entry that did ask for cld
// visibility but cannot serve Anthropic Messages is a genuine configuration
// error and is reported on stderr.
func listInstances() error {
	set, err := loadInstances()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(set.Enabled))
	for name := range set.Enabled {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Println(name)
	}
	for _, b := range set.Broken {
		fmt.Fprintf(os.Stderr, "cld: skipping instance %s: %s\n", b.Name, b.Reason)
	}
	return nil
}

// isKnownInstanceFallback lets official mode proceed when config loading fails
// and the argument is clearly not an instance request.
func isKnownInstanceFallback(arg string) bool {
	return strings.HasPrefix(arg, "-")
}

// loadInstances reads the instance file through the provider types. The cld_enable
// gate is applied inside LoadInstances, before any per-entry validation.
func loadInstances() (*instances.InstanceSet, error) {
	types, _, err := instances.LoadProviderTypes()
	if err != nil {
		return nil, err
	}
	return instances.LoadInstances(types, cldVisible)
}

// cldVisible is the cld_enable gate. It is applied before any validation, so an
// entry that never opted in cannot produce a diagnostic.
func cldVisible(r instances.RawInstance) bool {
	return r.CldEnable != nil && *r.CldEnable
}

// unavailableReason explains why a name in the instance file cannot be launched.
// `configured` is false when the name is absent entirely, in which case the
// caller keeps passing it through to claude.
func unavailableReason(name string, set *instances.InstanceSet) (string, bool) {
	for _, b := range set.Broken {
		if b.Name == name {
			return b.Reason, true
		}
	}
	for _, g := range set.GlobalDisabled {
		if g == name {
			return "global_disable is set to true", true
		}
	}
	for _, d := range set.Disabled {
		if d == name {
			return "cld_enable is not set to true", true
		}
	}
	return "", false
}

// runOfficial launches claude with every cld-managed variable cleared.
func runOfficial(argv []string) error {
	bin, err := ResolveClaudeBinary()
	if err != nil {
		return err
	}
	bin, err = mirrorClaude(bin)
	if err != nil {
		return err
	}
	return Launch(bin, argv, BuildEnv(OfficialEnv()))
}

// runInstance launches claude pointed at one instance.
func runInstance(inst *instances.Instance, def instances.Defaults, argv []string) error {
	cfgPath := modelConfigPath(inst.Name)

	if len(argv) > 0 && argv[0] == "_modelselect" {
		return RunModelSelect(inst, cfgPath)
	}

	sec := secret.Get(inst.SecretKeyName)
	if sec.Value == "" {
		// Model selection still works without a key (it can use the static list),
		// but launching cannot proceed.
		if !paths.FileExists(cfgPath) {
			fmt.Printf("No model config found for instance %q, running first-time setup...\n", inst.Name)
			if err := RunModelSelect(inst, cfgPath); err != nil {
				return err
			}
			sec = secret.Get(inst.SecretKeyName)
		}
		if sec.Value == "" {
			return fmt.Errorf("no API key for instance %q: %s\n%s", inst.Name, sec.Reason, secret.Hint(inst.SecretKeyName))
		}
	} else if !paths.FileExists(cfgPath) {
		fmt.Printf("No model config found for instance %q, running first-time setup...\n", inst.Name)
		if err := RunModelSelect(inst, cfgPath); err != nil {
			return err
		}
	}

	cfg, err := modelconfig.LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Primary() == "" {
		return fmt.Errorf("ANTHROPIC_MODEL not set in %s; run: cld %s _modelselect", cfgPath, inst.Name)
	}

	env := InstanceEnv(inst, sec.Value, inst.AnthropicWire)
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
	bin, err = mirrorClaude(bin)
	if err != nil {
		return err
	}

	args := buildLaunchArgs(def.CldSkipPermissions, argv)

	reportInstance(inst, cfg, env, def.CldSkipPermissions)
	return Launch(bin, args, BuildEnv(env))
}

// reportInstance prints what the next process will use, so a misconfiguration is
// visible before Claude starts.
func reportInstance(inst *instances.Instance, cfg *modelconfig.ModelConfig, env map[string]*string, skipPermissions bool) {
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
	if skipPermissions {
		fmt.Println("permissions: --dangerously-skip-permissions (from [defaults] cld_skip_permissions)")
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
	dir := paths.BinDir()
	if dir == "" {
		dir = "."
	}
	return paths.Join(dir, "cld."+instance+".toml")
}

func joinPath(dir, name string) string {
	if strings.HasSuffix(dir, string(os.PathSeparator)) {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}

// mirrorClaude gives the claude binary the second name that keeps the gateway
// connection off the process-name proxy rule.
func mirrorClaude(bin string) (string, error) {
	return mirror.Apply(bin, mirror.Options{
		Name:        "cldbin",
		OptOutEnv:   "CLD_NO_MIRROR",
		PinEnv:      "CLD_CLAUDE_BIN",
		FatalOnUnix: true,
	})
}

// buildLaunchArgs assembles the claude command line.
//
// The skip-permissions flag appears only when [defaults] cld_skip_permissions is
// true; otherwise claude keeps asking for approval.
func buildLaunchArgs(skipPermissions bool, argv []string) []string {
	if skipPermissions {
		return append([]string{"--dangerously-skip-permissions"}, argv...)
	}
	return argv
}
