package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// listReport deliberately contains account metadata only. Credential bytes and
// local paths stay out of the machine-readable output.
type listReport struct {
	Current  listCredential `json:"current"`
	Accounts []listAccount  `json:"accounts"`
}

type listCredential struct {
	Email  string `json:"email"`
	Expiry string `json:"expiry"`
}

type listAccount struct {
	Name   string `json:"name"`
	Email  string `json:"email"`
	Expiry string `json:"expiry"`
	Active bool   `json:"active"`
}

type listOptions struct {
	json bool
}

func parseListArgs(args []string) (listOptions, error) {
	var opts listOptions
	for _, arg := range args {
		switch arg {
		case "--json":
			opts.json = true
		case "-l", "--list":
			// Accept the flag before or after --json, like agp usage --json.
		case "--":
			// Allow the conventional end-of-options separator.
		default:
			return opts, fmt.Errorf("unexpected argument for --list: %s", arg)
		}
	}
	return opts, nil
}

func cmdList(jsonOutput bool) int {
	p := resolvePaths()
	if err := ensureVault(p); err != nil {
		return fail(err)
	}
	report, err := collectAccountList(p)
	if err != nil {
		return fail(err)
	}
	if !jsonOutput {
		return cmdStatus()
	}
	blob, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fail(err)
	}
	fmt.Println(string(blob))
	return 0
}

func collectAccountList(p paths) (listReport, error) {
	report := listReport{Accounts: make([]listAccount, 0)}
	live, liveErr := readLive(p)
	hasLive := liveErr == nil && len(bytes.TrimSpace(live)) > 0
	if hasLive {
		report.Current = listCredential{Email: credEmail(live), Expiry: credExpiry(live)}
	} else if !errors.Is(liveErr, errNoOSStoreCred) && !errors.Is(liveErr, os.ErrNotExist) {
		return report, liveErr
	}
	for _, name := range vaultAccounts() {
		data, err := os.ReadFile(filepath.Join(p.vault, name+".token"))
		if err != nil {
			return report, err
		}
		if !json.Valid(data) {
			return report, fmt.Errorf("invalid credential for account %s", name)
		}
		report.Accounts = append(report.Accounts, listAccount{
			Name:   name,
			Email:  credEmail(data),
			Expiry: credExpiry(data),
			Active: hasLive && bytes.Equal(bytes.TrimSpace(data), bytes.TrimSpace(live)),
		})
	}
	return report, nil
}
