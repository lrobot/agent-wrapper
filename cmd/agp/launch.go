package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// launchEnv builds the child environment: ambient identity overrides removed,
// file token storage forced, optional proxy and (for isolated mode) HOME.
func launchEnv(home string) []string {
	strip := make(map[string]bool, 8)
	for _, key := range stripList() {
		strip[key] = true
	}

	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strip[key] {
			continue
		}
		if home != "" && (key == "HOME" || key == "USERPROFILE") {
			continue
		}
		env = append(env, kv)
	}

	env = append(env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
	if home != "" {
		env = append(env, "HOME="+home, "USERPROFILE="+home)
	}
	if proxy := os.Getenv("AGY_PROXY"); proxy != "" {
		env = append(env,
			"HTTPS_PROXY="+proxy,
			"HTTP_PROXY="+proxy,
			"ALL_PROXY="+proxy,
		)
	}
	return env
}

// switchTo swaps the single live credential and hands the terminal to
// Antigravity. Memory and history are untouched because HOME stays shared.
func switchTo(name string, args []string, forceNoRun bool) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}
	if err := ensureVault(p); err != nil {
		return err
	}

	source := filepath.Join(p.vault, clean+".token")
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("unknown account '%s' (see: agp -l)", clean)
	}

	// Keep one copy of whatever was live before agp started switching, so
	// `agp -r` can put the user back where they were.
	if _, err := os.Stat(p.backup); errors.Is(err, os.ErrNotExist) {
		if live, err := readLive(p); err == nil && len(bytes.TrimSpace(live)) > 0 {
			if err := writeSecret(p.backup, live); err != nil {
				return err
			}
		}
	}

	if err := os.MkdirAll(p.cliDir, 0o700); err != nil {
		return err
	}
	if err := writeSecret(p.live, data); err != nil {
		return err
	}
	fmt.Printf("agp: switched to '%s' (%s) in shared home, on %s\n", clean, credEmail(data), platformName())

	if forceNoRun || noRun() {
		return nil
	}
	bin, err := agBinary()
	if err != nil {
		return err
	}
	return launch(bin, agArgs(args), launchEnv(""))
}

// switchOnly switches the credential and prints how to launch by hand.
func switchOnly(name string) error {
	if err := switchTo(name, nil, true); err != nil {
		return err
	}
	fmt.Println("AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 antigravity --dangerously-skip-permissions")
	return nil
}

// runIsolated gives one account its own HOME so several agents can run at the
// same time, while memory collections stay symlinked into the shared home.
func runIsolated(name string, args []string) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}

	source := filepath.Join(p.vault, clean+".token")
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("unknown account '%s' (see: agp -l)", clean)
	}

	home := filepath.Join(p.homes, clean)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, path := range []string{p.homes, home} {
		if err := os.Chmod(path, 0o700); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := writeSecret(filepath.Join(dir, "antigravity-oauth-token"), data); err != nil {
		return err
	}

	for _, name := range sharedStateDirs {
		shared := filepath.Join(p.cliDir, name)
		if err := os.MkdirAll(shared, 0o700); err != nil {
			return err
		}
		linkShared(shared, filepath.Join(dir, name))
	}
	for _, name := range sharedStateFiles {
		shared := filepath.Join(p.cliDir, name)
		if _, err := os.Stat(shared); err != nil {
			continue
		}
		linkShared(shared, filepath.Join(dir, name))
	}

	// Settings and trust stay per-agent on purpose; seed from the shared home
	// the first time so the isolated run does not start from defaults.
	settings := filepath.Join(dir, "settings.json")
	if _, err := os.Stat(settings); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(p.cliDir, "settings.json")); err == nil {
			if err := copySecret(filepath.Join(p.cliDir, "settings.json"), settings); err != nil {
				return err
			}
		}
	}

	fmt.Printf("agp: '%s' (%s) in isolated home %s (concurrent-safe)\n",
		clean, credEmail(data), displayPath(home))

	if noRun() {
		return nil
	}
	bin, err := agBinary()
	if err != nil {
		return err
	}
	return launch(bin, agArgs(args), launchEnv(home))
}

// addAccount logs a new account in interactively, then saves what it wrote.
func addAccount(name string, args []string) error {
	p := resolvePaths()
	clean, err := normalizeName(name)
	if err != nil {
		return err
	}
	if err := ensureVault(p); err != nil {
		return err
	}
	if err := os.MkdirAll(p.cliDir, 0o700); err != nil {
		return err
	}

	if live, err := readLive(p); err == nil && len(bytes.TrimSpace(live)) > 0 {
		if err := writeSecret(p.preSave, live); err != nil {
			return err
		}
	}
	if err := os.Remove(p.live); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	bin, err := agBinary()
	if err != nil {
		return err
	}
	// The login session ends by itself (or by Ctrl-C), so run it as a child
	// instead of replacing agp: the credential still has to be saved after.
	if err := runChild(bin, agArgs(args), launchEnv("")); err != nil {
		fmt.Fprintf(os.Stderr, "agp: antigravity exited with %v, saving whatever it wrote\n", err)
	}
	return saveCurrent(clean)
}

// linkShared points an isolated home at the shared state. Symlinks may fail on
// Windows without Developer Mode; that is reported once and the isolated home
// simply keeps its own copy.
func linkShared(shared, link string) {
	if _, err := os.Lstat(link); err == nil {
		return
	}
	if err := os.Symlink(shared, link); err != nil {
		fmt.Fprintf(os.Stderr,
			"agp: cannot share %s (%v); keeping it private to this home\n",
			filepath.Base(link), err)
	}
}

// agArgs is the fixed Antigravity command line agp always uses.
func agArgs(args []string) []string {
	return append([]string{"--dangerously-skip-permissions"}, args...)
}
