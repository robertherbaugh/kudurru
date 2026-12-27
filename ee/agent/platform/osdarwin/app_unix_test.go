//go:build unix

package osdarwin

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestApp(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077)) // everybody has to start it all the same
	folder, away := t.TempDir(), t.TempDir()
	link := filepath.Join(away, appName)
	for _, content := range []string{"one", "two"} { // new, and over an old one
		app, err := installApp(strings.NewReader(content), folder, "1.2.3-rc.1")
		if err != nil || app != filepath.Join(folder, appName) {
			t.Fatalf("%q, %v", app, err)
		}
		if b, err := os.ReadFile(appFile(app)); err != nil || string(b) != content {
			t.Errorf("%q, %v", b, err)
		}
		if err := linkApp(app, link); err != nil {
			t.Error(err)
		}
	}
	app := filepath.Join(folder, appName)
	want := map[string]fs.FileMode{
		".": 0o755, "Contents": 0o755, "Contents/MacOS": 0o755, "Contents/Resources": 0o755,
		"Contents/Info.plist": 0o644, "Contents/MacOS/Kudurru Agent": 0o755, "Contents/Resources/icon.icns": 0o644,
	}
	err := filepath.WalkDir(app, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(app, p)
		info, err := e.Info()
		if err != nil || info.Mode().Perm() != want[name] {
			t.Errorf("%s: mode %o, %v", name, info.Mode().Perm(), err)
		}
		delete(want, name)
		return nil
	})
	if err != nil || len(want) > 0 {
		t.Errorf("%v, missing %v", err, want)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 {
		t.Errorf("something stayed beside the application: %v, %v", entries, err)
	}

	if to, err := os.Readlink(link); err != nil || to != app {
		t.Errorf("%q, %v", to, err)
	}
	if err := unlinkApp(app, link); err != nil {
		t.Error(err)
	}
	if err := unlinkApp(app, link); err != nil {
		t.Errorf("again: %v", err)
	}
	// What somebody else has put there stays.
	if err := os.Mkdir(link, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := linkApp(app, link); err != nil {
		t.Error(err)
	}
	if err := unlinkApp(app, link); err != nil {
		t.Error(err)
	}
	if info, err := os.Lstat(link); err != nil || !info.IsDir() {
		t.Errorf("%v, %v", info, err)
	}
}

func TestBeside(t *testing.T) {
	dir := t.TempDir()
	self, path := filepath.Join(dir, programFile), filepath.Join(dir, trayFile)
	if err := os.WriteFile(self, nil, 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	if _, err := beside(self); !os.IsNotExist(err) {
		t.Errorf("nothing is there: %v", err)
	}
	private := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(private, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, put := range map[string]func() error{
		"a link":          func() error { return os.Symlink(private, path) },
		"another file":    func() error { return os.Link(private, path) },
		"a folder":        func() error { return os.Mkdir(path, 0o700) },
		"a pipe":          func() error { return syscall.Mkfifo(path, 0o700) },
		"not for its own": func() error { return os.WriteFile(path, nil, 0o600) },
	} {
		if err := put(); err != nil {
			t.Fatal(err)
		}
		if f, err := beside(self); err == nil {
			_ = f.Close()
			t.Errorf("took %s", name)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("icon"), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	f, err := beside(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
}

func TestPicture(t *testing.T) {
	brand, err := os.ReadFile("../../../../branding/assets/kudurru-icon-512.png")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(picture, brand) {
		t.Error("icon.png is not the icon of the brand")
	}
	if c, err := png.DecodeConfig(bytes.NewReader(picture)); err != nil || c.Width != 512 || c.Height != 512 {
		t.Errorf("%+v, %v: ic09 is for 512 x 512", c, err)
	}
	b := icns(picture)
	if string(b[:4]) != "icns" || int(binary.BigEndian.Uint32(b[4:])) != len(b) ||
		string(b[8:12]) != "ic09" || int(binary.BigEndian.Uint32(b[12:])) != len(b)-8 || !bytes.Equal(b[16:], picture) {
		t.Errorf("%q", b[:16])
	}
}
