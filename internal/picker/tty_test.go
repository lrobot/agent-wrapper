//go:build !windows

package picker

import (
	"os"
	"testing"
)

// /dev/null is a character device, so a ModeCharDevice check would claim it is
// interactive. That mistake makes the picker block on a read nobody can answer -
// which is exactly what happens when cdx is run from a script with stdin
// redirected.
func TestIsTerminalRejectsDevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if IsTerminal(f) {
		t.Fatal("/dev/null must not look like a terminal")
	}
}

// A pipe is likewise not a terminal.
func TestIsTerminalRejectsPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	if IsTerminal(r) {
		t.Fatal("a pipe must not look like a terminal")
	}
}
