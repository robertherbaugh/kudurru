//go:build unix

package osdarwin

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestInstall(t *testing.T) {
	me := uint32(os.Getuid()) //nolint:gosec // G115: a user
	top := t.TempDir()
	if err := os.Chmod(top, 0o755); err != nil { //nolint:gosec // G302: a folder
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "download")
	write := func(s string) {
		if err := os.WriteFile(src, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folder := filepath.Join(top, "Kudurru Agent")
	for _, content := range []string{"one", "two"} { // new, and over an old one
		write(content)
		dst, err := install(src, folder, top, me)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(dst); err != nil || string(b) != content { //nolint:gosec // G304: a file of the test
			t.Errorf("%q, %v", b, err)
		}
		if o, err := examine(dst); err != nil || o.Mode.Perm() != 0o755 {
			t.Errorf("%+v, %v", o, err)
		}
		if again, err := install(dst, folder, top, me); err != nil || again != dst {
			t.Errorf("the installed program again: %q, %v", again, err)
		}
	}
	// One that others can write is refused, also when it is there already.
	for _, what := range []string{folder, filepath.Join(folder, programFile), top} {
		if err := os.Chmod(what, 0o775); err != nil { //nolint:gosec // G302: what the test is about
			t.Fatal(err)
		}
		if _, err := install(filepath.Join(folder, programFile), folder, top, me); err == nil {
			t.Errorf("installed although others can write %s", what)
		}
		if err := os.Chmod(what, 0o755); err != nil { //nolint:gosec // G302: back
			t.Fatal(err)
		}
	}
	// A failure leaves the old one, and nothing of a new one.
	if _, err := install(src, folder, top, me+1); err == nil {
		t.Error("installed for another owner")
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 {
		t.Errorf("%v, %v", entries, err)
	}
	other := filepath.Join(top, "New")
	if _, err := install(src, other, top, me+1); err == nil {
		t.Error("installed for another owner")
	}
	if _, err := os.Lstat(other); err == nil {
		t.Error("the folder stayed after a failure")
	}
	// A folder that is a link.
	link := filepath.Join(top, "Link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	if _, err := install(src, link, top, me); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("installed through a link: %v", err)
	}
	if err := remove(folder); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(folder); err == nil {
		t.Error("the folder is still there")
	}
	if err := remove(folder); err != nil {
		t.Errorf("again: %v", err)
	}
}

// TestInstallUmask: root may have a strict umask. Every user starts the program all the
// same, for its status and for a pause.
func TestInstallUmask(t *testing.T) {
	me, top := uint32(os.Getuid()), t.TempDir()  //nolint:gosec // G115: a user
	if err := os.Chmod(top, 0o755); err != nil { //nolint:gosec // G302: a folder
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "download")
	if err := os.WriteFile(src, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer syscall.Umask(syscall.Umask(0o077))
	folder := filepath.Join(top, "Kudurru Agent")
	dst, err := install(src, folder, top, me)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{folder, dst} {
		if o, err := examine(p); err != nil || o.Mode.Perm() != 0o755 {
			t.Errorf("%+v, %v", o, err)
		}
	}
}

func TestPrepareState(t *testing.T) {
	me, top := uint32(os.Getuid()), t.TempDir() //nolint:gosec // G115: a user
	dir := filepath.Join(top, "state")
	for range 2 {
		if err := prepareState(dir, me); err != nil {
			t.Fatal(err)
		}
		if o, err := examine(dir); err != nil || o.Mode.Perm() != 0o700 {
			t.Errorf("%+v, %v", o, err)
		}
		if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // G302: corrected by the next call
			t.Fatal(err)
		}
	}
	if err := prepareState(dir, me+1); err == nil {
		t.Error("took a folder of somebody else")
	}
	link, file := filepath.Join(top, "link"), filepath.Join(top, "file")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, file} {
		if err := prepareState(p, me); err == nil {
			t.Errorf("took %s", p)
		}
	}
}
