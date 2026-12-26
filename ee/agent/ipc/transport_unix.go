//go:build unix

package ipc

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

const (
	statusSocket = "status.sock"
	adminSocket  = "admin.sock"
)

// Listen opens one of the two endpoints: status.sock for every local user, admin.sock
// for root only. The mode of the socket is what lets a caller in.
func Listen(admin bool) (net.Listener, error) { return listenIn(runDir, admin) }

// Dial opens an endpoint of the running service.
func Dial(ctx context.Context, admin bool) (net.Conn, error) { return dialIn(ctx, runDir, admin) }

func socket(admin bool) (name string, mode os.FileMode) {
	if admin {
		return adminSocket, 0o600
	}
	return statusSocket, 0o666
}

func listenIn(dir string, admin bool) (net.Listener, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: every user has to reach status.sock
		return nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // G302: the same, whatever the umask says
		return nil, err
	}
	// A socket that a crash left behind is replaced; one that answers is not. Two services
	// would fight over the DNS settings.
	if c, err := dialIn(context.Background(), dir, admin); err == nil {
		return nil, errors.Join(ErrRunning, c.Close())
	}
	// The socket gets its mode before anybody can find it, so that there is no moment in
	// which the umask decides.
	private, err := os.MkdirTemp(dir, ".new-") // mode 0700
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(private) }()
	name, mode := socket(admin)
	made, path := filepath.Join(private, name), filepath.Join(dir, name)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: made, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	err = os.Chmod(made, mode)
	if err == nil {
		err = os.Rename(made, path)
	}
	if err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return &unixListener{UnixListener: l, path: path}, nil
}

type unixListener struct {
	*net.UnixListener
	path string
	once sync.Once
	err  error
}

// Close removes the socket first, so that a command says "not running" at once and the
// file is gone when Accept returns. Only the first call does, because the path may belong
// to the next service afterwards.
func (l *unixListener) Close() error {
	l.once.Do(func() {
		_ = os.Remove(l.path)
		l.err = l.UnixListener.Close()
	})
	return l.err
}

func dialIn(ctx context.Context, dir string, admin bool) (net.Conn, error) {
	name, _ := socket(admin)
	c, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "unix", filepath.Join(dir, name))
	switch {
	case errors.Is(err, fs.ErrPermission):
		return nil, ErrDenied
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return nil, ErrNotRunning
	}
	return c, err
}

// User asks the kernel who opened the connection.
func User(c net.Conn) (string, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return "", errors.New("not a local connection")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return "", err
	}
	var uid uint32
	var peerErr error
	if err := raw.Control(func(fd uintptr) { uid, peerErr = peerUID(int(fd)) }); err != nil { //nolint:gosec // G115: a file descriptor
		return "", err
	}
	if peerErr != nil {
		return "", peerErr
	}
	return strconv.FormatUint(uint64(uid), 10), nil
}
