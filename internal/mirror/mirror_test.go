package mirror

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lrobot/cld/internal/paths"
)

// testOptions mirrors what cld asks for, so the shared mechanics are covered with
// the same names cld uses in production.
var testOptions = Options{
	Name:        "cldbin",
	OptOutEnv:   "CLD_NO_MIRROR",
	PinEnv:      "CLD_CLAUDE_BIN",
	FatalOnUnix: true,
}

// fakeBinary writes a small executable stand-in for the claude binary.
func fakeBinary(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// isolatedBinDir points binDir()'s fallback at a temporary directory, since it
// otherwise resolves through the real home directory.
func isolatedBinDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", bin, err)
	}
	return bin
}

func TestMirrorSkippedWhenDisabled(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "real")

	t.Setenv("CLD_NO_MIRROR", "1")
	t.Setenv("CLD_CLAUDE_BIN", "")

	got, err := Apply(src, testOptions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != src {
		t.Errorf("returned %q, want the original %q", got, src)
	}
	if paths.FileExists(filepath.Join(dir, "cldbin")) {
		t.Error("CLD_NO_MIRROR still created a mirror")
	}
}

func TestMirrorSkippedWhenClaudeBinPinned(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "real")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", src)

	got, err := Apply(src, testOptions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != src {
		t.Errorf("returned %q, want the original %q", got, src)
	}
	if paths.FileExists(filepath.Join(dir, "cldbin")) {
		t.Error("CLD_CLAUDE_BIN set still created a mirror")
	}
}

func TestMirrorCreatesHardlinkBesideClaude(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "real")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	dst, err := Apply(src, testOptions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(dir, "cldbin")
	if dst != want {
		t.Errorf("mirror at %q, want %q", dst, want)
	}
	if !paths.FileExists(want) {
		t.Fatal("mirror file missing")
	}
	if !SameFile(src, want) {
		t.Error("expected a hard link (same inode); got a copy")
	}
}

func TestMirrorIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "real")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	if _, err := Apply(src, testOptions); err != nil {
		t.Fatalf("first call: %v", err)
	}
	before, err := os.Stat(filepath.Join(dir, "cldbin"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Apply(src, testOptions); err != nil {
		t.Fatalf("second call: %v", err)
	}
	after, err := os.Stat(filepath.Join(dir, "cldbin"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("second call rebuilt the mirror instead of reusing it")
	}
}

func TestMirrorRefreshesWhenSourceIsReplaced(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "old")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	if _, err := Apply(src, testOptions); err != nil {
		t.Fatalf("first call: %v", err)
	}

	// An upgrade installs a new file with a new inode, exactly like mise.
	replaced := filepath.Join(dir, "claude-new")
	if err := os.WriteFile(replaced, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replaced, src); err != nil {
		t.Fatal(err)
	}

	if _, err := Apply(src, testOptions); err != nil {
		t.Fatalf("second call: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "cldbin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "new" {
		t.Errorf("mirror content %q, want %q", body, "new")
	}
}

func TestMirrorFallsBackToCopy(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "payload")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	LinkFn = func(string, string) error { return errors.New("EXDEV: cross-device link") }
	t.Cleanup(func() { LinkFn = os.Link })

	dst, err := Apply(src, testOptions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if SameFile(src, dst) {
		t.Error("expected a copy with its own inode, got a link")
	}
	body, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "payload" {
		t.Errorf("copy content %q, want %q", body, "payload")
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode %v, want 0755", info.Mode().Perm())
	}
}

func TestMirrorFallsBackToBinDirWhenClaudeDirIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows read-only directory semantics differ")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	dir := t.TempDir()
	src := fakeBinary(t, dir, "claude", "payload")
	bin := isolatedBinDir(t)

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	dst, err := Apply(src, testOptions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(bin, "cldbin")
	if dst != want {
		t.Errorf("mirror at %q, want the fallback %q", dst, want)
	}
	if !paths.FileExists(want) {
		t.Fatal("no mirror at the fallback location")
	}
}

func TestMirrorFailsWhenNoLocationIsWritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows only warns instead of failing")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	dir := t.TempDir()
	src := fakeBinary(t, dir, "claude", "payload")
	bin := isolatedBinDir(t)

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := os.Chmod(bin, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bin, 0o755) })

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	_, err := Apply(src, testOptions)
	if err == nil {
		t.Fatal("expected an error when neither location is writable")
	}
	if !strings.Contains(err.Error(), "CLD_NO_MIRROR=1") {
		t.Errorf("error should name the opt-out, got: %v", err)
	}
}

func TestMirrorConcurrentCallsLeaveNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	isolatedBinDir(t)
	src := fakeBinary(t, dir, "claude", "payload")

	t.Setenv("CLD_NO_MIRROR", "")
	t.Setenv("CLD_CLAUDE_BIN", "")

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Apply(src, testOptions)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent call failed: %v", err)
		}
	}

	if !SameFile(src, filepath.Join(dir, "cldbin")) {
		t.Error("mirror is not a link to the source after concurrent calls")
	}
	matches, err := filepath.Glob(filepath.Join(dir, "cldbin.tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Errorf("leftover temporary files: %v", matches)
	}
}
