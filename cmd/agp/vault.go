package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// saveCurrent stores the live credential under a vault name.
func saveCurrent(name string) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}
	if err := ensureVault(p); err != nil {
		return err
	}
	data, err := readLive(p)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return errNoCredential
	}
	dest := filepath.Join(p.vault, clean+".token")
	if err := writeSecret(dest, data); err != nil {
		return err
	}
	fmt.Printf("saved '%s' -> %s\n", clean, credEmail(data))
	return nil
}

// cmdStatus prints the current account, the vault and any isolated homes.
func cmdStatus() int {
	p := resolvePaths()
	if err := ensureVault(p); err != nil {
		return fail(err)
	}

	fmt.Printf("platform   : %s\n", platformName())
	if bin, err := agBinary(); err == nil {
		fmt.Printf("binary     : %s\n", bin)
	} else {
		fmt.Printf("binary     : <missing>\n")
	}
	fmt.Printf("token mode : file (keyring bypassed via AGY_CLI_FORCE_FILE_TOKEN_STORAGE)\n")

	live, liveErr := readLive(p)
	hasLive := liveErr == nil && len(bytes.TrimSpace(live)) > 0
	if !hasLive {
		fmt.Printf("live cred  : none\n")
		fmt.Printf("account    : <not logged in>\n")
		printHomes(p)
		return 0
	}

	fmt.Printf("live cred  : file\n")
	fmt.Printf("account    : %s\n", credEmail(live))
	fmt.Printf("expires    : %s\n", credExpiry(live))
	fmt.Printf("vault      : %s\n", displayPath(p.vault))

	entries, err := os.ReadDir(p.vault)
	if err != nil {
		return fail(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// Hidden files such as .live-before-switch.token are agp bookkeeping,
		// not saved accounts.
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".token") {
			continue
		}
		names = append(names, strings.TrimSuffix(name, ".token"))
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Printf("  (vault empty)\n")
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(p.vault, name+".token"))
		if err != nil {
			continue
		}
		mark := ""
		if bytes.Equal(bytes.TrimSpace(data), bytes.TrimSpace(live)) {
			mark = "  <== active"
		}
		fmt.Printf("  %-12s %s%s\n", name, credEmail(data), mark)
	}

	printHomes(p)
	return 0
}

// printHomes lists isolated homes created by concurrent mode.
func printHomes(p paths) {
	entries, err := os.ReadDir(p.homes)
	if err != nil || len(entries) == 0 {
		return
	}
	fmt.Printf("agent homes: %s\n", displayPath(p.homes))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		token := filepath.Join(p.homes, entry.Name(), ".gemini", "antigravity-cli", "antigravity-oauth-token")
		data, err := os.ReadFile(token)
		email := "?"
		if err == nil {
			email = credEmail(data)
		}
		fmt.Printf("  %-12s %s\n", entry.Name(), email)
	}
}

// wipe deletes a saved account and its isolated home.
func wipe(name string) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(p.vault, clean+".token")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.RemoveAll(filepath.Join(p.homes, clean)); err != nil {
		return err
	}
	fmt.Printf("wiped %s\n", clean)
	return nil
}

// restoreLive puts back the credential captured before the first switch.
func restoreLive() error {
	p := resolvePaths()
	data, err := os.ReadFile(p.backup)
	if err != nil {
		return errors.New("no pre-switch backup")
	}
	if err := writeSecret(p.live, data); err != nil {
		return err
	}
	fmt.Printf("restored %s\n", credEmail(data))
	return nil
}

// importOSStore copies the keychain / secret-service credential into the vault.
func importOSStore(name string) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}
	if err := ensureVault(p); err != nil {
		return err
	}
	raw, err := readOSStore()
	if err != nil {
		return err
	}
	data, err := normalizeCredential(raw)
	if err != nil {
		return err
	}
	dest := filepath.Join(p.vault, clean+".token")
	if err := writeSecret(dest, data); err != nil {
		return err
	}
	fmt.Printf("imported '%s' -> %s\n", clean, credEmail(data))
	return nil
}

// importAISW migrates every antigravity profile from an aisw install.
func importAISW() error {
	p := resolvePaths()
	root := filepath.Join(p.aisw, "profiles", "antigravity")
	if !isAISWProfile(root) {
		return fmt.Errorf("no aisw antigravity profiles at %s", root)
	}
	if err := ensureVault(p); err != nil {
		return err
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	imported := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		source := filepath.Join(root, name, "keyring-secret.json")
		raw, err := os.ReadFile(source)
		if err != nil {
			continue
		}
		data, err := normalizeCredential(raw)
		if err != nil {
			fmt.Printf("  %-8s -> (unreadable, skipped)\n", name)
			continue
		}
		if data, err = stripWriterID(data); err != nil {
			fmt.Printf("  %-8s -> (unreadable, skipped)\n", name)
			continue
		}
		if err := writeSecret(filepath.Join(p.vault, name+".token"), data); err != nil {
			fmt.Printf("  %-8s -> (write failed: %v)\n", name, err)
			continue
		}
		fmt.Printf("  %-8s -> %s\n", name, credEmail(data))
		imported++
	}
	if imported == 0 {
		return errors.New("no aisw antigravity profiles imported")
	}
	return nil
}
