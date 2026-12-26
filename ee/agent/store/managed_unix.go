//go:build unix

package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// readOwned reads a policy file by rule 10 of 11.10: it counts only when root owns it,
// nobody else can write it and it is not a link. owner is 0 outside tests.
func readOwned(path string, owner uint32) ([]byte, Problem, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed path of this package
	if errors.Is(err, fs.ErrNotExist) {
		return nil, NoProblem, nil
	}
	if errors.Is(err, syscall.ELOOP) {
		return nil, Untrusted, fmt.Errorf("%s is a link", path)
	}
	if err != nil {
		return nil, Invalid, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, Invalid, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.Mode().IsRegular():
		return nil, Untrusted, fmt.Errorf("%s is not a regular file", path)
	case !ok || stat.Uid != owner:
		return nil, Untrusted, fmt.Errorf("%s does not belong to root", path)
	case info.Mode().Perm()&0o022 != 0:
		return nil, Untrusted, fmt.Errorf("others than root can write %s", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxManaged+1))
	if err != nil {
		return nil, Invalid, err
	}
	if info.Mode().Perm()&0o044 != 0 {
		return b, Readable, nil
	}
	return b, NoProblem, nil
}
