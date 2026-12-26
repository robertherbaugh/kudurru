package oslinux

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fill leaves no room on the disk of a folder.
func fill(t *testing.T, dir string) {
	t.Helper()
	f, err := os.CreateTemp(dir, "filler")
	must(t, err)
	defer func() { _ = f.Close() }()
	for err == nil {
		_, err = f.WriteString(strings.Repeat("x", 1024))
	}
	if !errors.Is(err, unix.ENOSPC) {
		t.Fatal(err)
	}
}

// TestLinuxFullDisk: a disk without room for one more block keeps neither the agent nor the
// script from giving /etc/resolv.conf back, and does not damage it while the agent steers.
// It needs a disk of its own, so only root can run it; hack/agent-linux-e2e.sh does.
func TestLinuxFullDisk(t *testing.T) {
	mount := func(t *testing.T, at, options string) {
		must(t, os.Mkdir(at, 0o755)) //nolint:gosec // G301: like /etc
		if err := unix.Mount("test", at, "tmpfs", 0, options); err != nil {
			if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("no disk for this test: %v", err)
		}
		t.Cleanup(func() { _ = unix.Unmount(at, unix.MNT_DETACH) })
	}
	content := "# by hand\n" + strings.Repeat("# a long comment\n", 40) + "nameserver 192.168.1.1\n"
	for _, by := range []string{"release", "script"} {
		for _, both := range []bool{false, true} { // is the state folder on the full disk, too?
			t.Run(by, func(t *testing.T) {
				l := newLaptop(t)
				mount(t, l.path("disk"), "size=64k")
				for _, name := range []string{"etc", "state"} {
					if name == "etc" || both {
						must(t, errors.Join(os.Remove(l.path(name)), os.Mkdir(l.path("disk/"+name), 0o700), os.Symlink("disk/"+name, l.path(name))))
					}
				}
				l.write("etc/resolv.conf", content)
				must(t, os.Chmod(l.path("etc/resolv.conf"), 0o604)) //nolint:gosec // G302: any mode has to come back
				before := l.picture()
				o := l.boot()
				must(t, o.Steer(t.Context(), open()))
				fill(t, l.path("disk"))
				l.exit(o)
				if by == "script" {
					l.runScript()
				} else {
					o = l.boot()
					must(t, o.Release(t.Context()))
					l.clean()
					l.exit(o)
				}
				if after := l.picture(); after != before {
					t.Errorf("before:\n%s\nafter:\n%s", before, after)
				}
				// Now there is no room to steer.
				fill(t, l.path("disk"))
				o = l.boot()
				if err := o.Steer(t.Context(), open()); !errors.Is(err, unix.ENOSPC) {
					t.Errorf("steered on a full disk: %v", err)
				}
				must(t, o.Release(t.Context()))
				l.exit(o)
				if after := l.picture(); after != before {
					t.Errorf("before:\n%s\nafter:\n%s", before, after)
				}
			})
		}
	}
	t.Run("a link", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "disk")
		mount(t, dir, "size=64k,nr_inodes=2")
		path := filepath.Join(dir, "resolv.conf")
		must(t, os.WriteFile(path, []byte(marker), 0o600))
		must(t, put(path, original{Link: "/run/resolv.conf"}))
		if to, err := os.Readlink(path); err != nil || to != "/run/resolv.conf" {
			t.Errorf("%q, %v", to, err)
		}
	})
}
