//go:build unix

package ipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// TestSockets: the two files with their rights, the user from the kernel, and what a
// program hears when nobody listens.
func TestSockets(t *testing.T) {
	// A socket path is short on every system, and that of t.TempDir can be too long.
	base, err := os.MkdirTemp("", "ipc")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(base) }()
	dir := filepath.Join(base, "run")
	old := syscall.Umask(0o077) // of a daemon
	defer syscall.Umask(old)
	if _, err := dialIn(t.Context(), dir, false); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("without a folder: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	server := NewServer(func(_ context.Context, c Caller, _ Request, reply func(Response) error) error {
		if c.User != strconv.Itoa(os.Getuid()) {
			t.Errorf("the kernel says %q", c.User)
		}
		if c.Admin {
			return reply(Response{OK: true, Code: "admin"})
		}
		return reply(Response{OK: true, Code: "status"})
	})
	ended := make(chan error, 2)
	for admin, mode := range map[bool]os.FileMode{false: 0o666, true: 0o600} {
		l, err := listenIn(dir, admin)
		if err != nil {
			t.Fatal(err)
		}
		name, _ := socket(admin)
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != mode || info.Mode()&os.ModeSocket == 0 {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("the folder: %v, %v", info.Mode(), err)
		}
		go func() { ended <- server.Serve(ctx, l, admin, User) }()
	}
	for admin, want := range map[bool]string{false: "status", true: "admin"} {
		c, err := dialIn(t.Context(), dir, admin)
		if err != nil {
			t.Fatal(err)
		}
		if a, err := Do(t.Context(), c, Request{Op: OpStatus}); err != nil || a.Code != want {
			t.Errorf("%s: %+v, %v", want, a, err)
		}
		// A second service does not take the place of one that runs.
		if _, err := listenIn(dir, admin); !errors.Is(err, ErrRunning) {
			t.Errorf("%s: a second listener: %v", want, err)
		}
	}
	cancel()
	for range 2 {
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := dialIn(t.Context(), dir, false); !errors.Is(err, ErrNotRunning) {
		t.Errorf("after the end: %v", err)
	}

	// A crash leaves the file behind; it says "not running" and is replaced.
	raw, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, statusSocket), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	raw.SetUnlinkOnClose(false)
	_ = raw.Close()
	if _, err := dialIn(t.Context(), dir, false); !errors.Is(err, ErrNotRunning) {
		t.Errorf("after a crash: %v", err)
	}
	l, err := listenIn(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if rightsCount(t, dir) {
		if err := os.Chmod(filepath.Join(dir, statusSocket), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := dialIn(t.Context(), dir, false); !errors.Is(err, ErrDenied) {
			t.Errorf("without the right: %v", err)
		}
	}
	_ = l.Close()
	if _, err := User(nil); err == nil {
		t.Error("no connection has a user")
	}
}

// rightsCount reports whether file modes stop this process; those of root, and of a user
// with its capabilities, do not.
func rightsCount(t *testing.T, dir string) bool {
	t.Helper()
	path := filepath.Join(dir, "closed")
	if err := os.WriteFile(path, nil, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()
	f, err := os.Open(path) //nolint:gosec // G304: made above
	if err == nil {
		_ = f.Close()
		t.Log("this user passes every file mode, so a refusal cannot be tried")
	}
	return err != nil
}
