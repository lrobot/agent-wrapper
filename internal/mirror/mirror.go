// Package mirror makes an executable reachable under a second name.
//
// Proxifier matches on process name, and the profile in this workspace forces
// anything called `claude` (or `claude*`) and `codex` (or `codex*`) through a
// SOCKS5 proxy. Launching the same executable as `cldbin` / `cdxbin` keeps the
// gateway connection direct, which is why the TypeScript launcher created such a
// copy. Go cld dropped the behaviour during its rewrite; this package restores it
// for both launchers.
//
// The mirror is a hard link when the filesystem allows one, so an extra 380 MB
// per installed version never lands on disk. Copying is the fallback for
// cross-device targets and filesystems without link support.
package mirror

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lrobot/cld/internal/paths"
)

// Indirection so tests can force the fallback path without a second filesystem.
var (
	LinkFn = os.Link
	CopyFn = copyFile
)

// Options configures one mirror launch.
type Options struct {
	// Name is the second file name, without extension: "cldbin" or "cdxbin".
	Name string
	// OptOutEnv names the environment variable that disables mirroring, e.g.
	// "CLD_NO_MIRROR". A non-empty value short-circuits to the original path.
	OptOutEnv string
	// PinEnv names the environment variable that pins the binary. When set the
	// operator has named the executable, so it is honoured unchanged.
	PinEnv string
	// FatalOnUnix distinguishes the launcher contracts: an unmirrorable binary on
	// Unix is fatal for both cld and cdx, but Windows only warns.
	FatalOnUnix bool
}

// Apply returns a path to src that will not be intercepted by a process-name proxy
// rule.
//
// The first target is `<name>` beside src; when that directory is read-only - Nix
// stores and system-wide installs - the mirror lands in ~/.local/bin instead,
// which is on PATH and needs no elevated write.
//
// A failure on Unix is fatal to the launch: silently continuing would hand the
// gateway traffic to the proxy, which is the exact problem this package exists to
// prevent. Windows only warns, mirroring the TypeScript contract, because no
// equivalent process-name matcher has been verified there.
func Apply(src string, opt Options) (string, error) {
	if opt.OptOutEnv != "" && os.Getenv(opt.OptOutEnv) != "" {
		return src, nil
	}
	if opt.PinEnv != "" && paths.EnvOr(opt.PinEnv, "") != "" {
		return src, nil
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	base := opt.Name + ext

	candidates := []string{filepath.Join(filepath.Dir(src), base)}
	if dir := paths.BinDir(); dir != "" {
		alt := filepath.Join(dir, base)
		if alt != candidates[0] {
			candidates = append(candidates, alt)
		}
	}

	var lastErr error
	for _, dst := range candidates {
		if err := ensure(src, dst); err != nil {
			lastErr = err
			continue
		}
		return dst, nil
	}

	msg := fmt.Sprintf("cannot mirror %s (%v); gateway traffic may be forced through the proxy. "+
		"set %s=1 to accept that, or make %s writable",
		src, lastErr, opt.OptOutEnv, filepath.Dir(candidates[0]))
	if runtime.GOOS == "windows" || !opt.FatalOnUnix {
		fmt.Fprintf(os.Stderr, "WARNING: %s\n", msg)
		return src, nil
	}
	return "", errors.New(msg)
}

// ensure builds dst as a link or copy of src, leaving dst unchanged when it
// already points at src.
//
// Writes go to a per-process temporary name first so two launchers starting
// together cannot delete each other's half-written target.
func ensure(src, dst string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if SameFile(src, dst) {
		return nil
	}

	sweepTemps(dst)
	tmp := fmt.Sprintf("%s.tmp-%d", dst, os.Getpid())
	_ = os.Remove(tmp)

	if err := LinkFn(src, tmp); err != nil {
		if err := CopyFn(src, tmp, srcInfo.Mode()); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}

	// Windows refuses to rename onto an existing file.
	if runtime.GOOS == "windows" {
		_ = os.Remove(dst)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// sweepTemps drops leftovers from a crashed or concurrent run on Windows, where a
// rename onto a live image fails and the loser of that race leaves its temporary
// file behind. Unix never needs this - rename is always atomic there - so the
// sweep is skipped to keep the hot path to two stats.
func sweepTemps(dst string) {
	if runtime.GOOS != "windows" {
		return
	}
	matches, err := filepath.Glob(dst + ".tmp-*")
	if err != nil {
		return
	}
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// SameFile reports whether dst already resolves to src's inode, which covers a
// missing dst and a stale one without consulting timestamps.
//
// The TypeScript launcher compared mtimes and thus never refreshed: mise-installed
// binaries carry an epoch-0 mtime, so the source never looked newer than the copy.
func SameFile(src, dst string) bool {
	a, err := os.Stat(src)
	if err != nil {
		return false
	}
	b, err := os.Stat(dst)
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
}

// copyFile duplicates src to dst, giving dst the same permission bits. It is the
// fallback for filesystems that reject hard links (cross-device, FAT/exFAT).
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, mode.Perm())
}
