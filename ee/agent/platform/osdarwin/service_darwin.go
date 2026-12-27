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
	// Written beside its place first: launchd must never read half a file.
	f, err := os.CreateTemp(filepath.Dir(plistFile), "."+Label+".*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	err = errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close()) // launchd refuses one that others can write
	if err == nil {
		err = os.Rename(f.Name(), plistFile)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return d.start(ctx)
}

// Stop ends the service. It starts again at the next boot. One that does not run, or does
// not exist, is a success.
func Stop(ctx context.Context) error { return daemon{run, pause}.stop(ctx) }

// Unregister removes the service and the program.
func Unregister(ctx context.Context) error {
	if err := Stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(plistFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return remove(programFolder)
}
