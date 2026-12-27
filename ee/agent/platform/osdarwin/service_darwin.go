package osdarwin

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Register makes launchd start the program at every boot, and now.
func Register(ctx context.Context, program string) error {
	text, err := plist(program)
	if err != nil {
		return err
	}
	d := daemon{run, pause}
	if err := d.stop(ctx); err != nil {
		return err
	}
	if err := writePlist(plistFile, text); err != nil {
		return err
	}
	return d.start(ctx)
}

// writePlist writes the file beside its place first: launchd must never read half of one.
func writePlist(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+Label+".*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	err = errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close()) // launchd refuses one that others can write
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// RegisterIcon installs the application of the agent and starts it for the person at the
// screen; everybody else gets it with the next login. Its program lies beside self, the
// running program, as in the archive of a release. Without it, one that is installed
// already stays. Register has made the program folder.
func RegisterIcon(ctx context.Context, self, version string) error {
	in, err := beside(self)
	if errors.Is(err, fs.ErrNotExist) {
		if _, old := os.Lstat(filepath.Join(programFolder, appName)); old == nil {
			return nil
		}
	}
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	app, err := installApp(in, programFolder, version)
	if err != nil {
		return err
	}
	text, err := sessionPlist(appFile(app))
	if err != nil {
		return err
	}
	if err := writePlist(iconPlist, text); err != nil {
		return err
	}
	linked := linkApp(app, appLink)
	d, uid := daemon{run, pause}, atScreen()
	if uid == 0 {
		d.endIcon(ctx, uid)
		return linked
	}
	return errors.Join(linked, d.showIcon(ctx, uid))
}

// atScreen is the person whose desktop is on the screen, or 0: the console belongs to
// root while nobody is logged in.
func atScreen() uint32 {
	o, err := examine("/dev/console")
	if err != nil {
		return 0
	}
	return o.Owner
}

// unregisterIcon removes what RegisterIcon made.
func unregisterIcon(ctx context.Context) error {
	daemon{run, pause}.endIcon(ctx, atScreen())
	app := filepath.Join(programFolder, appName)
	err := os.Remove(iconPlist)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return errors.Join(err, unlinkApp(app, appLink), os.RemoveAll(app))
}

// Stop ends the service. It starts again at the next boot. One that does not run, or does
// not exist, is a success.
func Stop(ctx context.Context) error { return daemon{run, pause}.stop(ctx) }

// Unregister removes the service, the icon and the program.
func Unregister(ctx context.Context) error {
	if err := Stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(plistFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := unregisterIcon(ctx); err != nil {
		return err
	}
	return remove(programFolder)
}
