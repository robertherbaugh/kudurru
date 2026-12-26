package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// Limits of the log files, for the systems whose services have no log of their own
// (Windows, macOS). On Linux the service writes to standard error, which systemd keeps.
const (
	logFiles = 5
	logSize  = 2 << 20
	logDir   = "logs"
	logName  = "agent.log"
)

// LogFile is an io.Writer over agent.log in the folder logs of the state folder; at 2 MB
// it becomes agent.1.log, and five files are kept.
type LogFile struct {
	dir string

	mu   sync.Mutex
	f    *os.File
	size int64
}

// LogFile opens the log.
func (s *Store) LogFile() (*LogFile, error) {
	l := &LogFile{dir: filepath.Join(s.dir, logDir)}
	if err := os.Mkdir(l.dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if info, err := os.Lstat(l.dir); err != nil || !info.IsDir() {
		return nil, errors.Join(fmt.Errorf("%s is not a folder", l.dir), err)
	}
	return l, l.open()
}

func (l *LogFile) path(n int) string {
	if n == 0 {
		return filepath.Join(l.dir, logName)
	}
	return filepath.Join(l.dir, fmt.Sprintf("agent.%d.log", n))
}

func (l *LogFile) open() error {
	path := l.path(0)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // G304: a fixed name in the state folder
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	l.f, l.size = f, info.Size()
	return nil
}

// Write implements io.Writer.
func (l *LogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, fs.ErrClosed
	}
	if l.size+int64(len(p)) > logSize {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *LogFile) rotate() error {
	err := l.f.Close()
	l.f = nil
	for n := logFiles - 1; n > 0; n-- {
		if e := os.Rename(l.path(n-1), l.path(n)); e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return errors.Join(err, l.open())
}

// Close ends the log.
func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
