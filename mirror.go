// mirror.go: make the real claude binary reachable under a second name.
//
// Proxifier matches on process name, and the profile in this workspace forces
// anything called `claude` (or `claude*`) through a SOCKS5 proxy. Launching the
// same executable as `cldbin` keeps the gateway connection direct, which is why
// the TypeScript launcher - not this one - created that copy. Go cld dropped the
// behaviour during the rewrite; this file restores it.
//
// The mirror is a hard link when the filesystem allows one, so an extra 380 MB
// per installed claude version never lands on disk. Copying is the fallback for
// cross-device targets and filesystems without link support.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// Indirection so tests can force the fallback path without a second filesystem.
var (
	linkFn = os.Link
	copyFn = copyFile
)

// MirrorClaudeBinary returns a path to the claude binary that will not be
// intercepted by a process-name proxy rule.
//
// Two explicit opt-outs short-circuit to src unchanged:
//
//	CLD_NO_MIRROR=1      the operator wants the real process name
//	CLD_CLAUDE_BIN set   the operator named the binary, so honour it
//
// The first target is `cldbin` beside claude (what the TS launcher produced);
// when that directory is read-only - Nix stores and system-wide installs - the
// mirror lands in ~/.local/bin instead, which is on PATH and needs no elevated
// write.
//
// A failure on Unix is fatal to the launch: silently continuing would hand the
// gateway traffic to the proxy, which is the exact problem this function
// exists to prevent. Windows only warns, mirroring the TS contract, because no
// equivalent process-name matcher has been verified there.
func MirrorClaudeBinary(src string) (string, error) {
	if os.Getenv("CLD_NO_MIRROR") != "" {
		return src, nil
	}
	if envOr("CLD_CLAUDE_BIN", "") != "" {
		return src, nil
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	candidates := []string{filepath.Join(filepath.Dir(src), "cldbin"+ext)}
	if dir := binDir(); dir != "" {
		alt := filepath.Join(dir, "cldbin"+ext)
		if alt != candidates[0] {
			candidates = append(candidates, alt)
		}
	}

	var lastErr error
	for _, dst := range candidates {
		if err := ensureMirror(src, dst); err != nil {
			lastErr = err
			continue
		}
		return dst, nil
	}

	msg := fmt.Sprintf("cannot mirror %s (%v); gateway traffic may be forced through the proxy. "+
		"set CLD_NO_MIRROR=1 to accept that, or make %s writable",
		src, lastErr, filepath.Dir(candidates[0]))
	if runtime.GOOS == "windows" {
		fmt.Fprintf(os.Stderr, "WARNING: %s\n", msg)
		return src, nil
	}
	return "", errors.New(msg)
}

// ensureMirror builds dst as a link or copy of src, leaving dst unchanged when it
// already points at src.
//
// Writes go to a per-process temporary name first so two cld processes starting
// together cannot delete each other's half-written target.
func ensureMirror(src, dst string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if sameFile(src, dst) {
		return nil
	}

	sweepMirrorTemps(dst)
	tmp := fmt.Sprintf("%s.tmp-%d", dst, os.Getpid())
	_ = os.Remove(tmp)

	if err := linkFn(src, tmp); err != nil {
		if err := copyFn(src, tmp, srcInfo.Mode()); err != nil {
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

// sweepMirrorTemps drops leftovers from a crashed or concurrent run on Windows,
// where a rename onto a live image fails and the loser of that race leaves its
// temporary file behind. Unix never needs this - rename is always atomic there -
// so the sweep is skipped to keep the hot path to two stats.
func sweepMirrorTemps(dst string) {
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

// sameFile reports whether dst already resolves to src's inode, which covers a
// missing dst and a stale one without consulting timestamps.
//
// The TS launcher compared mtimes and thus never refreshed: mise-installed
// claude binaries carry an epoch-0 mtime, so the source never looked newer than
// the copy.
func sameFile(src, dst string) bool {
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
