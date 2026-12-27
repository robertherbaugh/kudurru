package oslinux

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// place is a small disk that belongs to the user of the test.
type place struct {
	t         *testing.T
	top, self string
	owner     uint32
}

func newPlace(t *testing.T) *place {
	t.Helper()
	top := t.TempDir()
	must(t, os.Chmod(top, 0o755))                                                                  //nolint:gosec // G302: like the root of a disk
	p := &place{t: t, top: top, self: filepath.Join(top, "download"), owner: uint32(os.Geteuid())} //nolint:gosec // G115: a user
	must(t, os.WriteFile(p.self, []byte("the program"), 0o700))                                    //nolint:gosec // G306: a program
	return p
}

func (p *place) dir(name string, mode os.FileMode) string {
	p.t.Helper()
	path := filepath.Join(p.top, name)
	must(p.t, os.MkdirAll(path, 0o755)) //nolint:gosec // G301: of this test
	must(p.t, os.Chmod(path, mode))
	return path
}

func (p *place) install() (string, error) {
	return installProgram(p.self, p.top, filepath.Join(p.top, "opt/kudurru-agent/bin"), p.owner)
}

func TestInstallProgram(t *testing.T) {
	p := newPlace(t)
	for range 2 { // a second time over the first
		dst, err := p.install()
		must(t, err)
		info, err := os.Stat(dst)
		must(t, err)
		if dst != filepath.Join(p.top, "opt/kudurru-agent/bin/kudurru-agent") || info.Mode() != 0o755 {
			t.Errorf("%s %v", dst, info.Mode())
		}
		if b, _ := os.ReadFile(dst); string(b) != "the program" { //nolint:gosec // G304: of this test
			t.Errorf("%q", b)
		}
	}
	// The program in its place installs itself.
	p.self = filepath.Join(p.top, "opt/kudurru-agent/bin/kudurru-agent")
	if dst, err := p.install(); err != nil || dst != p.self {
		t.Errorf("%s %v", dst, err)
	}
	if left, _ := filepath.Glob(filepath.Join(p.top, "opt/kudurru-agent/bin/*")); len(left) != 1 {
		t.Errorf("left %q", left)
	}
}

// TestInstallRefusesOpenFolders: a program that somebody else could replace is never
// registered, and nothing is left behind (11.10, rule 1).
func TestInstallRefusesOpenFolders(t *testing.T) {
	for name, set := range map[string]func(p *place){
		"the folder":        func(p *place) { p.dir("opt/kudurru-agent/bin", 0o777) },
		"for the group":     func(p *place) { p.dir("opt/kudurru-agent/bin", 0o775) },
		"a folder above it": func(p *place) { p.dir("opt/kudurru-agent/bin", 0o755); p.dir("opt/kudurru-agent", 0o757) },
		"two above it":      func(p *place) { p.dir("opt", 0o777) },
		"the root":          func(p *place) { p.dir("", 0o777) },
		"a sticky folder":   func(p *place) { p.dir("opt", 0o777|os.ModeSticky) },
		"a link to an open folder": func(p *place) {
			to := p.dir("home/user", 0o777)
			must(p.t, os.Symlink(to, filepath.Join(p.top, "opt")))
		},
		"a relative link out": func(p *place) { must(p.t, os.Symlink("../../../../../../../../tmp", filepath.Join(p.top, "opt"))) },
		"a circle of links":   func(p *place) { must(p.t, os.Symlink("opt", filepath.Join(p.top, "opt"))) },
		"a file":              func(p *place) { must(p.t, os.WriteFile(filepath.Join(p.top, "opt"), nil, 0o600)) },
		"a package": func(p *place) {
			p.dir("usr/lib/systemd/system", 0o755)
			must(p.t, os.WriteFile(filepath.Join(p.top, packageUnit), nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t)
			set(p)
			before := tree(t, p.top)
			if dst, err := p.install(); err == nil {
				t.Errorf("installed at %s", dst)
			}
			if after := tree(t, p.top); after != before {
				t.Errorf("before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
	t.Run("another owner", func(t *testing.T) {
		p := newPlace(t)
		p.owner++
		if _, err := p.install(); err == nil || !strings.Contains(err.Error(), "does not belong to root") {
			t.Errorf("got %v", err)
		}
	})
}

func tree(t *testing.T, top string) string {
	t.Helper()
	var b strings.Builder
	must(t, filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		b.WriteString(path + " " + info.Mode().String() + "\n")
		return err
	}))
	return b.String()
}

// TestInstallFollowsLinksOfRoot: /opt may be a link to another disk.
func TestInstallFollowsLinksOfRoot(t *testing.T) {
	p := newPlace(t)
	must(t, os.Symlink(p.dir("var/opt", 0o755), filepath.Join(p.top, "opt")))
	_, err := p.install()
	must(t, err)
	if _, err := os.Stat(filepath.Join(p.top, "var/opt/kudurru-agent/bin/kudurru-agent")); err != nil {
		t.Error(err)
	}
}

func TestInstallFromAPackage(t *testing.T) {
	p := newPlace(t)
	for _, path := range []string{packageUnit, packageProgram} {
		p.dir(filepath.Dir(path), 0o755)
		must(t, os.WriteFile(filepath.Join(p.top, path), nil, 0o755)) //nolint:gosec // G306: a program
	}
	p.self = filepath.Join(p.top, packageProgram)
	if dst, err := p.install(); err != nil || dst != p.self {
		t.Errorf("%s %v", dst, err)
	}
	if _, err := os.Stat(filepath.Join(p.top, "opt")); err == nil {
		t.Error("made a second copy")
	}
}

// TestPrepareState is rule 2 of 11.10.
func TestPrepareState(t *testing.T) {
	owner := uint32(os.Geteuid()) //nolint:gosec // G115: a user
	dir := filepath.Join(t.TempDir(), "state")
	for range 2 {
		must(t, prepareState(dir, owner))
		if info, err := os.Lstat(dir); err != nil || info.Mode() != fs.ModeDir|0o700 {
			t.Fatalf("%v %v", info.Mode(), err)
		}
		must(t, os.Chmod(dir, 0o777)) //nolint:gosec // G302: the next round corrects it
	}
	if err := prepareState(dir, owner+1); err == nil {
		t.Error("takes the folder of another user")
	}
	link := dir + ".link"
	must(t, os.Symlink(dir, link))
	if err := prepareState(link, owner); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("a link: %v", err)
	}
	file := dir + ".file"
	must(t, os.WriteFile(file, nil, 0o600))
	if prepareState(file, owner) == nil {
		t.Error("takes a file")
	}
	if err := prepareState(filepath.Join(dir, "missing", "state"), owner); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}
