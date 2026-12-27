//go:build unix

package osdarwin

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	programFolder = "/Library/Kudurru Agent"
	programFile   = "kudurru-agent"
)

// object is a file or a folder with what matters of its owner and mode.
type object struct {
	Path  string
	Mode  fs.FileMode
	Owner uint32
}

// safe is rule 1 of dev-docs/device-agent.md 11.10 for one of them: it belongs to owner,
// which is root outside of tests, nobody else can write to it, and it is no link. The
// sticky bit of a folder such as /tmp does not help: others can still add something.
func (o object) safe(owner uint32) error {
	switch {
	case o.Mode&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a link to another place", o.Path)
	case o.Owner != owner:
		return fmt.Errorf("%s does not belong to root", o.Path)
	case o.Mode.Perm()&0o022 != 0:
		return fmt.Errorf("others than root can change %s", o.Path)
	default:
		return nil
	}
}

// checkProgram judges the program, its folder and all folders above it.
func checkProgram(path []object, owner uint32) error {
	if len(path) < 2 || !path[0].Mode.IsRegular() {
		return errors.New("the place of the program is not complete")
	}
	for i, o := range path {
		if err := o.safe(owner); err != nil {
			return err
		}
		if i > 0 && !o.Mode.IsDir() {
			return fmt.Errorf("%s is not a folder", o.Path)
		}
	}
	return nil
}

// checkState judges the folder of the state before its mode is corrected.
func checkState(o object, owner uint32) error {
	switch {
	case o.Mode&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a link to another place; delete it and try again", o.Path)
	case !o.Mode.IsDir():
		return fmt.Errorf("%s is not a folder; delete it and try again", o.Path)
	case o.Owner != owner:
		return fmt.Errorf("%s does not belong to root; delete this folder, or rename it, and try again", o.Path)
	default:
		return nil
	}
}

func examine(path string) (object, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return object{}, err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return object{}, errors.New("the system does not say whom the file belongs to")
	}
	return object{Path: path, Mode: info.Mode(), Owner: s.Uid}, nil
}

// upwards examines path and every folder above it, up to top.
func upwards(path, top string) ([]object, error) {
	var out []object
	for p := path; ; p = filepath.Dir(p) {
		o, err := examine(p)
		if err != nil {
			return nil, err
		}
		if out = append(out, o); p == top || p == filepath.Dir(p) {
			return out, nil
		}
	}
}

// checkPlace judges the installed program and every folder above it.
func checkPlace(program, top string, owner uint32) error {
	path, err := upwards(program, top)
	if err != nil {
		return err
	}
	return checkProgram(path, owner)
}

// install copies src into folder, which it makes when it is missing. top is the root of
// the disk outside of tests.
func install(src, folder, top string, owner uint32) (_ string, err error) {
	dst := filepath.Join(folder, programFile)
	have, err := os.Stat(dst)
	if err == nil {
		if from, err := os.Stat(src); err != nil {
			return "", err
		} else if os.SameFile(have, from) {
			return dst, checkPlace(dst, top, owner)
		}
	}
	made := false
	switch err := os.Mkdir(folder, 0o755); { //nolint:gosec // G301: everybody may start the program
	case err == nil:
		made = true
	case !errors.Is(err, fs.ErrExist):
		return "", err
	}
	fresh := ""
	defer func() {
		if err != nil {
			if fresh != "" {
				_ = os.Remove(fresh)
			}
			if made {
				_ = os.Remove(folder)
			}
		}
	}()
	if made {
		if err := os.Chmod(folder, 0o755); err != nil { //nolint:gosec // G302: whatever the umask says
			return "", err
		}
	}
	folders, err := upwards(folder, top) // before anything is written there
	if err != nil {
		return "", err
	}
	for _, o := range folders {
		if err := o.safe(owner); err != nil {
			return "", err
		}
	}
	in, err := os.Open(src) //nolint:gosec // G304: the running program
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.CreateTemp(folder, programFile+".*.new")
	if err != nil {
		return "", err
	}
	fresh = out.Name()
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Chmod(0o755), out.Sync(), out.Close()); err != nil {
		return "", err
	}
	// Judged before it takes the place of an old one, so a failure leaves that alone.
	if err := checkPlace(fresh, top, owner); err != nil {
		return "", err
	}
	if o, err := examine(dst); err == nil && !o.Mode.IsRegular() {
		return "", fmt.Errorf("%s is no program; delete it and try again", dst)
	}
	return dst, os.Rename(fresh, dst)
}

// remove deletes the program, and its folder if nothing else is in it.
func remove(folder string) error {
	if err := os.Remove(filepath.Join(folder, programFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(folder); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
		return err
	}
	return nil
}

// prepareState makes the folder of the state, or corrects the mode of its own.
func prepareState(dir string, owner uint32) error {
	err := os.Mkdir(dir, 0o700)
	if err == nil || !errors.Is(err, fs.ErrExist) {
		return err
	}
	o, err := examine(dir)
	if err != nil {
		return err
	}
	if err := checkState(o, owner); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700) //nolint:gosec // G302: a folder
}
