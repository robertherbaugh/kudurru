//go:build unix

package store

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestReadOwned: a policy counts only when root owns it, nobody else can write it and it
// is no link (11.10, rule 10). The test plays root with its own user ID.
func TestReadOwned(t *testing.T) {
	dir, me := t.TempDir(), uint32(os.Getuid()) //nolint:gosec // G115: a user ID
	path := filepath.Join(dir, "managed.json")
	write := func(mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		must(t, os.WriteFile(path, []byte(`{"HideTray":true}`), 0o600))
		must(t, os.Chmod(path, mode))
	}
	check := func(what string, owner uint32, want Problem, content bool) {
		t.Helper()
		b, p, err := readOwned(path, owner)
		if p != want || (b != nil) != content || (err != nil) != (want == Untrusted || want == Invalid) {
			t.Errorf("%s: %q, %q, %v", what, b, p, err)
		}
	}
	check("missing", me, NoProblem, false)
	write(0o600)
	check("0600", me, NoProblem, true)
	check("of somebody else", me+1, Untrusted, false)
	write(0o644)
	check("0644", me, Readable, true)
	for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
		write(mode)
		check(mode.String(), me, Untrusted, false)
	}
	write(0o600)
	must(t, os.Rename(path, filepath.Join(dir, "real")))
	must(t, os.Symlink(filepath.Join(dir, "real"), path))
	check("link", me, Untrusted, false)
	must(t, os.Remove(path))
	must(t, os.Mkdir(path, 0o700))
	check("folder", me, Untrusted, false)
	must(t, os.Remove(path))
	// A pipe must not keep the service waiting for a writer.
	must(t, syscall.Mkfifo(path, 0o600))
	done := make(chan struct{})
	go func() { defer close(done); check("pipe", me, Untrusted, false) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it waits for a pipe")
	}
}
