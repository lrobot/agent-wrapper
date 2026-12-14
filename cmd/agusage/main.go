package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/lrobot/cld/internal/instances"
	"github.com/lrobot/cld/internal/usage"
)

var version = "dev"

const usageText = `agusage - unified quota, rate-limit window, balance, and reset-time checker.

USAGE
  agusage [options] [name]

OPTIONS
  -j, --json              Output structured JSON
  -y, --yaml              Output structured YAML
      --source <mode>     Source filter: all (default), instance, agp
      --no-agp            Skip agp accounts (same as --source instance)
  -i, --instance <name>   Query only the named instance or agp account
  -h, --help              Show this help
  -v, --version           Show version

CONFIGURATION
  ~/.agent_instances.toml    Set usage_enable = true on instances to query.
                             Optional flat overrides: usage_adapter, usage_method,
                             usage_url, usage_auth, usage_proxy, usage_token_cmd.
  provider-types.toml        Provides [provider_types.<type>.usage] defaults.
`

type options struct {
	json     bool
	yaml     bool
	source   string
	instance string
	help     bool
	version  bool
}

func parseArgs(args []string) (options, error) {
	opts := options{source: "all"}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-h", "--help":
			opts.help = true
		case "-v", "--version":
			opts.version = true
		case "-j", "--json":
			opts.json = true
		case "-y", "--yaml":
			opts.yaml = true
		case "--no-agp":
			opts.source = "instance"
		case "--source":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--source requires a value (all|instance|agp)")
			}
			i++
			opts.source = args[i]
		case "-i", "--instance":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s requires a name", arg)
			}
			i++
			opts.instance = args[i]
		default:
			if len(arg) > 0 && arg[0] == '-' {
				return opts, fmt.Errorf("unknown flag %q (try --help)", arg)
			}
			if opts.instance != "" {
				return opts, fmt.Errorf("unexpected argument %q", arg)
			}
			opts.instance = arg
		}
	}
	switch opts.source {
	case "all", "instance", "agp":
	default:
		return opts, fmt.Errorf("invalid --source %q (expected all, instance, or agp)", opts.source)
	}
	if opts.json && opts.yaml {
		return opts, fmt.Errorf("--json and --yaml are mutually exclusive")
	}
	return opts, nil
}

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "agusage:", err)
		os.Exit(2)
	}
	if opts.help {
		fmt.Print(usageText)
		return
	}
	if opts.version {
		fmt.Printf("agusage %s\n", version)
		return
	}

	now := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var instItems []usage.Item
	var agpItems []usage.Item

	var wg sync.WaitGroup
	if opts.source == "all" || opts.source == "instance" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			instItems = collectInstances(ctx, opts.instance, now)
		}()
	}
	if opts.source == "all" || opts.source == "agp" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := usage.FetchAGP(ctx)
			if err != nil {
				if opts.source == "agp" {
					agpItems = []usage.Item{{
						Source: "agp",
						Type:   "antigravity",
						Name:   "agp",
						Error:  err.Error(),
					}}
				}
				return
			}
			for _, it := range items {
				if opts.instance == "" || it.Name == opts.instance {
					agpItems = append(agpItems, it)
				}
			}
		}()
	}
	wg.Wait()

	allItems := make([]usage.Item, 0, len(instItems)+len(agpItems))
	allItems = append(allItems, instItems...)
	allItems = append(allItems, agpItems...)

	report := usage.Report{
		FetchedAt: now.Format(time.RFC3339),
		Items:     allItems,
	}

	switch {
	case opts.json:
		if err := usage.RenderJSON(os.Stdout, report); err != nil {
			fmt.Fprintln(os.Stderr, "agusage:", err)
			os.Exit(1)
		}
	case opts.yaml:
		if err := usage.RenderYAML(os.Stdout, report); err != nil {
			fmt.Fprintln(os.Stderr, "agusage:", err)
			os.Exit(1)
		}
	default:
		usage.RenderTable(os.Stdout, report)
	}
}

func collectInstances(ctx context.Context, filterName string, now time.Time) []usage.Item {
	types, _, err := instances.LoadProviderTypes()
	if err != nil {
		return []usage.Item{{
			Source: "instance",
			Name:   "provider-types",
			Type:   "config",
			Error:  err.Error(),
		}}
	}
	set, err := instances.LoadInstances(types, func(r instances.RawInstance) bool {
		return r.UsageEnable != nil && *r.UsageEnable
	})
	if err != nil {
		return []usage.Item{{
			Source: "instance",
			Name:   "instances",
			Type:   "config",
			Error:  err.Error(),
		}}
	}

	var names []string
	for name := range set.Enabled {
		if filterName == "" || name == filterName {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	items := make([]usage.Item, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(idx int, inst *instances.Instance) {
			defer wg.Done()
			items[idx] = usage.FetchInstance(ctx, inst, now)
		}(i, set.Enabled[name])
	}
	wg.Wait()

	for _, b := range set.Broken {
		if filterName == "" || b.Name == filterName {
			items = append(items, usage.Item{
				Source: "instance",
				Name:   b.Name,
				Type:   "config",
				Error:  b.Reason,
			})
		}
	}
	return items
}
