// Package main: cdx launches Codex CLI against a configured gateway instance.
//
// It mirrors cld's shape but speaks a different protocol. Codex only supports the
// Responses API, so an instance is usable here only when its responses wire is
// enabled. Configuration reaches codex through a generated profile file selected
// with `codex -p`, and the API key travels in an environment variable named by
// that profile's env_key - it is never written to disk.
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/mirror"
	"github.com/lrobot/cld/internal/modelconfig"
	"github.com/lrobot/cld/internal/secret"
)

// version is injected at build time via -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const usage = `cdx - run Codex CLI against a configured gateway

Usage:
  cdx                        official mode (no instance, transparent to codex)
  cdx <instance> [args...]   run Codex through <instance>
  cdx --list                 list instances enabled for cdx (codex_enable = true)
  cdx <instance> _modelselect
                             select a live /models subset for the Codex /model menu
  cdx completion <shell>     print completion for bash, zsh or pwsh
  cdx --version              print version

cdx only uses the responses wire, because that is the only wire_api codex speaks.
Instances without it are reported, not silently skipped.

Environment:
  AGENT_INSTANCES_CONFIG  override the instance file
  AGENT_PROVIDER_TYPES    override the provider types file
  CDX_CODEX_BIN           override the codex binary (no cdxbin mirror)
  CDX_NO_MIRROR           set to skip the cdxbin process-name mirror
  CDX_PROFILE_DIR         override where generated profiles are written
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
			fmt.Printf("cdx %s\n", version)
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

	if len(argv) > 0 {
		if inst, ok := set.Enabled[argv[0]]; ok {
			return runInstance(inst, set.Defaults, argv[1:])
		}
		if reason, configured := unavailableReason(argv[0], set); configured {
			return fmt.Errorf("instance %q is not available to cdx: %s", argv[0], reason)
		}
	}
	return runOfficial(argv)
}

// listInstances prints the instances cdx may launch, one per line on stdout so the
// output stays usable in a pipeline and in shell completion. Entries that did opt
// in but cannot serve the Responses API are configuration errors and go to stderr.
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
		fmt.Fprintf(os.Stderr, "cdx: skipping instance %s: %s\n", b.Name, b.Reason)
	}
	return nil
}

// isKnownInstanceFallback lets official mode proceed when config loading fails and
// the argument is clearly not an instance request.
func isKnownInstanceFallback(arg string) bool {
	return strings.HasPrefix(arg, "-")
}

// loadInstances reads the instance file and keeps the codex_enable entries that
// also expose a responses endpoint.
//
// The opt-in gate runs before validation; the responses requirement is checked
// after it, because `codex_enable = true` without responses is a real
// misconfiguration the operator wants to hear about.
func loadInstances() (*instances.InstanceSet, error) {
	types, _, err := instances.LoadProviderTypes()
	if err != nil {
		return nil, err
	}
	set, err := instances.LoadInstances(types, codexVisible)
	if err != nil {
		return nil, err
	}

	var usable []instances.SkippedInstance
	for name, inst := range set.Enabled {
		if inst.ResponsesWire != "" {
			continue
		}
		usable = append(usable, instances.SkippedInstance{
			Name:   name,
			Reason: "codex only supports the responses wire; add \"responses\" to this instance's wires",
		})
		delete(set.Enabled, name)
	}
	set.Broken = append(set.Broken, usable...)
	sort.Slice(set.Broken, func(i, j int) bool { return set.Broken[i].Name < set.Broken[j].Name })
	return set, nil
}

// codexVisible is the codex_enable gate.
func codexVisible(r instances.RawInstance) bool {
	return r.CodexEnable != nil && *r.CodexEnable
}

// unavailableReason explains why a name in the instance file cannot be launched.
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
			return "codex_enable is not set to true", true
		}
	}
	return "", false
}

// runOfficial launches codex unchanged, with no instance environment.
func runOfficial(argv []string) error {
	bin, err := ResolveCodexBinary()
	if err != nil {
		return err
	}
	bin, err = mirrorCodex(bin)
	if err != nil {
		return err
	}
	return Launch(bin, argv, BuildEnv(nil))
}

// runInstance launches codex through one instance.
func runInstance(inst *instances.Instance, def instances.Defaults, argv []string) error {
	if !instanceNamePattern.MatchString(inst.Name) {
		return fmt.Errorf("invalid profile instance name %q", inst.Name)
	}
	cfgPath := modelConfigPath(inst.Name)

	if len(argv) > 0 && argv[0] == "_modelselect" {
		return RunModelSelect(inst, cfgPath)
	}

	sec := secret.Get(inst.SecretKeyName)
	if sec.Value == "" {
		return fmt.Errorf("no API key for instance %q: %s\n%s", inst.Name, sec.Reason, secret.Hint(inst.SecretKeyName))
	}

	cfg, err := modelconfig.LoadModelConfig(cfgPath)
	if err != nil {
		return err
	}
	catalog := cfg.CodexCatalog()
	if len(catalog) == 0 {
		fmt.Printf("No models selected for instance %q, running first-time setup...\n", inst.Name)
		if err := RunModelSelect(inst, cfgPath); err != nil {
			return err
		}
		cfg, err = modelconfig.LoadModelConfig(cfgPath)
		if err != nil {
			return err
		}
		catalog = cfg.CodexCatalog()
	}
	if len(catalog) == 0 {
		return fmt.Errorf("no models selected in %s; run: cdx %s _modelselect", cfgPath, inst.Name)
	}

	// The first catalog entry is the starting model; codex's /model menu offers the
	// rest from the generated catalog.
	model := catalog[0]
	catalogFile, err := writeCatalog(inst.Name, catalog, cfg.Context)
	if err != nil {
		return err
	}

	profile := profileName(inst.Name)
	profilePath, err := writeProfile(inst, model)
	if err != nil {
		return err
	}

	bin, err := ResolveCodexBinary()
	if err != nil {
		return err
	}
	bin, err = mirrorCodex(bin)
	if err != nil {
		return err
	}

	env := map[string]*string{envKeyName(inst.Name): strPtr(sec.Value)}

	args := buildLaunchArgs(profile, def.CdxBypassApprovals, argv)

	reportInstance(inst, model, profilePath, catalogFile, len(catalog), def.CdxBypassApprovals)
	return Launch(bin, args, BuildEnv(env))
}

// reportInstance prints what the next process will use, so a misconfiguration is
// visible before codex starts.
func reportInstance(inst *instances.Instance, model, profilePath, catalogFile string, catalogSize int, bypassApprovals bool) {
	fmt.Printf("instance: %s  type: %s\n", inst.Name, inst.TypeName)
	fmt.Printf("base_url: %s\n", inst.ResponsesWire)
	fmt.Printf("wire_api: responses\n")
	fmt.Printf("model: %s  (catalog: %d models)\n", model, catalogSize)
	fmt.Printf("profile: %s\n", profilePath)
	fmt.Printf("catalog: %s\n", catalogFile)
	fmt.Printf("auth: %s (from the secret store, passed in the environment)\n", envKeyName(inst.Name))
	if bypassApprovals {
		fmt.Println("approvals: --dangerously-bypass-approvals-and-sandbox (from [defaults] cdx_bypass_approvals)")
	}
}

func strPtr(s string) *string { return &s }

// buildLaunchArgs assembles the codex command line.
//
// The bypass flag appears only when [defaults] cdx_bypass_approvals = true: it
// drops the sandbox as well as the prompts, so it is never implied by cld's
// setting.
func buildLaunchArgs(profile string, bypassApprovals bool, argv []string) []string {
	args := []string{"-p", profile}
	if bypassApprovals {
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	}
	return append(args, argv...)
}

// mirrorCodex gives the codex binary the second name that keeps the gateway
// connection off the process-name proxy rule.
func mirrorCodex(bin string) (string, error) {
	return mirror.Apply(bin, mirror.Options{
		Name:        "cdxbin",
		OptOutEnv:   "CDX_NO_MIRROR",
		PinEnv:      "CDX_CODEX_BIN",
		FatalOnUnix: true,
	})
}
