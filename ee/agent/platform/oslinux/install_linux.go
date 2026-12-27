package oslinux

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Where the program is: a package puts it into /usr/bin, "kudurru-agent install" into a
// folder of its own.
const (
	ProgramDir     = "/opt/kudurru-agent/bin"
	ProgramName    = "kudurru-agent"
	packageProgram = "/usr/bin/" + ProgramName
	packageUnit    = "/usr/lib/systemd/system/" + Unit
)

// InstallProgram implements platform.OS.
func (o *OS) InstallProgram(src string) (string, error) {
	return installProgram(src, "/", ProgramDir, 0)
}

// installProgram copies src to the folder dir and returns the path of the copy. owner is
// root outside tests, and top the folder down from which owners and rights count.
func installProgram(src, top, dir string, owner uint32) (dst string, err error) {
	if _, err := os.Stat(filepath.Join(top, packageUnit)); err == nil {
		if src != filepath.Join(top, packageProgram) {
			return "", errors.New("the package kudurru-agent is installed; use the package manager of this system for another version")
		}
		return src, trusted(top, src, owner)
	}
	dst = filepath.Join(dir, ProgramName)
	made, err := makeTrusted(top, dir, owner)
	defer func() {
		if err != nil {
			for _, d := range made { // the deepest one first
				_ = os.Remove(d)
			}
		}
	}()
	if err != nil {
		return "", err
	}
	if same(src, dst) {
		return dst, trusted(top, dst, owner)
	}
	in, err := os.OpenFile(src, os.O_RDONLY|unix.O_NONBLOCK, 0) //nolint:gosec // G304: the running program
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	if info, err := in.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(fmt.Errorf("%s is not a file", src), err)
	}
	out, err := os.CreateTemp(dir, ProgramName+".*.new")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0o755)
	}
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err == nil {
		err = os.Rename(out.Name(), dst)
	}
	if err != nil {
		return "", errors.Join(err, os.Remove(out.Name()))
	}
	return dst, nil
}

func same(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// makeTrusted makes the folder and checks it and every folder above it, down from top, by
// rule 1 of 11.10. It returns the folders that it made, the deepest one first.
func makeTrusted(top, dir string, owner uint32) (made []string, err error) {
	parent := filepath.Dir(dir)
	if dir != top && parent != dir {
		if made, err = makeTrusted(top, parent, owner); err != nil {
			return made, err
		}
	}
	switch err := os.Mkdir(dir, 0o755); { //nolint:gosec // G301: programs are for everybody
	case err == nil:
		made = append([]string{dir}, made...)
		if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // G302: whatever the umask says
			return made, err
		}
	case !errors.Is(err, fs.ErrExist):
		return made, err
	}
	return made, trusted(top, dir, owner)
}

// linksAtMost ends a circle of links.
const linksAtMost = 16

// trusted reports an error unless path and every folder above it, down from top, belong to
// owner and nobody else can write them. A link in a folder that only the owner can write is
// the owner's own; then what it leads to has to be trusted as well.
func trusted(top, path string, owner uint32) error { return trustedAfter(top, path, owner, 0) }

func trustedAfter(top, path string, owner uint32, links int) error {
	path, top = filepath.Clean(path), filepath.Clean(top)
	rest, err := filepath.Rel(top, path)
	if err != nil || rest == ".." || strings.HasPrefix(rest, "../") {
		return fmt.Errorf("%s is not below %s", path, top)
	}
	at := top
	parts := strings.Split(rest, "/")
	if rest == "." {
		parts = nil
	}
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			at = filepath.Join(at, parts[i])
		}
		info, err := os.Lstat(at)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != owner {
			return fmt.Errorf("%s does not belong to root, so its owner could replace the program", at)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if links == linksAtMost {
				return fmt.Errorf("%s: too many links", path)
			}
			to, err := os.Readlink(at)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(at), to)
			}
			return trustedAfter(top, filepath.Join(append([]string{to}, parts[i+1:]...)...), owner, links+1)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("others than root can write %s, so they could replace the program", at)
		}
		if !info.IsDir() && i < len(parts)-1 {
			return fmt.Errorf("%s is not a folder", at)
		}
	}
	return nil
}

// PrepareState implements platform.OS.
func (o *OS) PrepareState() error {
	return prepareState(o.paths.state, uint32(os.Geteuid())) //nolint:gosec // G115: 0 for the service
}

// prepareState makes the folder of the state, or checks it by rule 2 of 11.10.
func prepareState(dir string, owner uint32) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	// Through a handle, so that nobody exchanges the folder between a check and its use.
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0) //nolint:gosec // G304: the state folder
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		return fmt.Errorf("%s is a link or a file and not a folder; remove it, then try again", dir)
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != owner {
		return fmt.Errorf("%s belongs to another user; remove it, then try again", dir)
	}
	if info.Mode().Perm() != 0o700 {
		return f.Chmod(0o700)
	}
	return nil
}
