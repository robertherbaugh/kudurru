//go:build unix

package osdarwin

import (
	_ "embed" // for the icon
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// The application is what a person sees of the agent: an icon in the menu bar and a window
// (dev-docs/device-agent.md 11.3). It lies in the program folder, which only root can
// change, because launchd starts it for every user. In the folder of the applications is
// only a link to it: every administrator can write there without a password.
const (
	appName = "Kudurru Agent.app"
	appLink = "/Applications/" + appName

	trayFile = "kudurru-agent-tray" // its program, as in the archive of a release

	unfinished = "." + appName + ".*" // the folder in which installApp works
)

// appFile is the program in an application.
func appFile(app string) string { return filepath.Join(app, "Contents", "MacOS", appProgram) }

// picture is branding/assets/kudurru-icon-512.png.
//
//go:embed icon.png
var picture []byte

// icns packs one picture of 512 x 512 pixels the way macOS wants the icon of an
// application. macOS makes the smaller ones from it.
func icns(png []byte) []byte {
	const head = 8                                                                     // a type of four letters and a length, which counts the head too
	out := binary.BigEndian.AppendUint32([]byte("icns"), uint32(2*head+len(png)))      //nolint:gosec // G115: a few kilobytes
	out = binary.BigEndian.AppendUint32(append(out, "ic09"...), uint32(head+len(png))) //nolint:gosec // G115: as above
	return append(out, png...)
}

// beside opens the program of the icon that lies in the folder of self, the running
// program. Root reads it there and everybody can read the copy, so it must be no way to a
// file that is private: it is no link, it belongs to whom self belongs to, and it is a
// program.
func beside(self string) (*os.File, error) {
	path := filepath.Join(filepath.Dir(self), trayFile)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed name beside the running program
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			err = fmt.Errorf("%s is a link to another place", path)
		}
		return nil, err
	}
	mine, err := os.Stat(self)
	if err == nil {
		err = sameKind(f, mine)
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func sameKind(f *os.File, self fs.FileInfo) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	a, known := info.Sys().(*syscall.Stat_t)
	b, both := self.Sys().(*syscall.Stat_t)
	switch {
	case !known || !both:
		return errors.New("the system does not say whom the file belongs to")
	case !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0:
		return fmt.Errorf("%s is no program", f.Name())
	case a.Uid != b.Uid:
		return fmt.Errorf("%s belongs to somebody else than %s", f.Name(), programFile)
	}
	return nil
}

// installApp makes the application in folder, which install has made and judged, and
// returns its place. An old one is there until the new one is complete.
func installApp(program io.Reader, folder, version string) (_ string, err error) {
	info, err := infoPlist(version)
	if err != nil {
		return "", err
	}
	fresh, err := os.MkdirTemp(folder, unfinished)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(fresh)) }()
	app := filepath.Join(fresh, appName)
	// Everybody may start it, whatever the umask of root says.
	for _, d := range []string{app, filepath.Join(app, "Contents"), filepath.Join(app, "Contents", "MacOS"), filepath.Join(app, "Contents", "Resources")} {
		if err := errors.Join(os.Mkdir(d, 0o755), os.Chmod(d, 0o755)); err != nil { //nolint:gosec // G301, G302: see above
			return "", err
		}
	}
	out, err := os.OpenFile(appFile(app), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) //nolint:gosec // G302, G304: see above
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, program)
	if err := errors.Join(err, out.Chmod(0o755), out.Sync(), out.Close()); err != nil {
		return "", err
	}
	for name, content := range map[string][]byte{"Info.plist": []byte(info), filepath.Join("Resources", appIcon+".icns"): icns(picture)} {
		p := filepath.Join(app, "Contents", name)
		if err := errors.Join(os.WriteFile(p, content, 0o644), os.Chmod(p, 0o644)); err != nil { //nolint:gosec // G306, G302: see above
			return "", err
		}
	}
	dst := filepath.Join(folder, appName)
	if err := swap(app, dst, filepath.Join(fresh, "old")); err != nil {
		return "", err
	}
	return dst, nil
}

// swap moves app to dst, and what was at dst to old. When that fails, dst is as before.
func swap(app, dst, old string) error {
	if err := os.Rename(dst, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := os.Rename(app, dst)
	if err == nil {
		return nil
	}
	if back := os.Rename(old, dst); !errors.Is(back, fs.ErrNotExist) {
		err = errors.Join(err, back)
	}
	return err
}

// removeApp removes the application, its link, and what an installApp that was killed has
// left. The folder of the program could not go with that in it.
func removeApp(folder, link string) error {
	app := filepath.Join(folder, appName)
	left, err := filepath.Glob(filepath.Join(folder, unfinished))
	for _, p := range append(left, app) {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return errors.Join(err, unlinkApp(app, link))
}

// linkApp puts the application into the folder where people look for it. What is there and
// does not come from here stays.
func linkApp(app, link string) error {
	err := os.Symlink(app, link)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

// unlinkApp takes away what linkApp made.
func unlinkApp(app, link string) error {
	if to, err := os.Readlink(link); err != nil || to != app {
		return nil //nolint:nilerr // nothing is there, or it is not ours
	}
	return os.Remove(link)
}
