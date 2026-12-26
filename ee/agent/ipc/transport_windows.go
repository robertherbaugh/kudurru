package ipc

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"runtime"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// The pipes. A normal user cannot create a pipe under ProtectedPrefix\Administrators,
// so nobody can take the place of the service before it starts.
const (
	statusPipe = `\\.\pipe\ProtectedPrefix\Administrators\KudurruAgent\status`
	adminPipe  = `\\.\pipe\ProtectedPrefix\Administrators\KudurruAgent\admin`

	// clientAccess is reading and writing without the right to create an instance of the
	// pipe. go-winio refuses callers from the network.
	clientAccess = 0x12019b

	// SY is LocalSystem, BA the administrators, IU who is logged on interactively.
	statusRights = `D:P(A;;0x12019b;;;IU)(A;;GA;;;SY)(A;;GA;;;BA)`
	adminRights  = `D:P(A;;GA;;;SY)(A;;GA;;;BA)`
)

// The library comes from the system folder (11.10, rule 4 of dev-docs/device-agent.md).
var (
	advapi32          = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonate   = advapi32.NewProc("ImpersonateNamedPipeClient")
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = kernel32.NewProc("WaitNamedPipeW")
)

func pipe(admin bool) (path, rights string) {
	if admin {
		return adminPipe, adminRights
	}
	return statusPipe, statusRights
}

// Listen opens one of the two endpoints: status for everybody who is logged on, admin
// for LocalSystem and administrators. The access list of the pipe is what lets a
// caller in.
func Listen(admin bool) (net.Listener, error) {
	path, rights := pipe(admin)
	// go-winio asks for the first instance of the pipe, so this fails while another process
	// has it.
	l, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: rights, InputBufferSize: 4096, OutputBufferSize: 4096})
	if err == nil {
		return l, nil
	}
	if (errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrExist)) && exists(path) {
		return nil, ErrRunning
	}
	return nil, err
}

// exists reports whether a pipe has an instance. It waits for none: Windows says at once
// that there is no such pipe, and "timeout" is an answer of one that is busy.
func exists(path string) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	ok, _, err := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), 1) //nolint:gosec // G103: a structure of the system
	return ok != 0 || !errors.Is(err, fs.ErrNotExist)
}

// Dial opens an endpoint of the running service.
func Dial(ctx context.Context, admin bool) (net.Conn, error) {
	path, _ := pipe(admin)
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	// The service may learn who calls and may not act for him.
	c, err := winio.DialPipeAccessImpLevel(ctx, path, clientAccess, winio.PipeImpLevelIdentification)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return nil, ErrDenied
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrNotRunning
	}
	return c, err
}

// User asks the system who opened the connection. The service takes on the identity of the
// caller for a moment, as Windows has it for the pipe. The number of the caller's process
// would not do: he may end that process, and the number gets a new owner.
func User(c net.Conn) (string, error) {
	p, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return "", errors.New("not a local connection")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ok, _, err := procImpersonate.Call(p.Fd()); ok == 0 {
		return "", err
	}
	defer func() {
		if err := windows.RevertToSelf(); err != nil {
			// The thread would go on with the rights of a user. That never happens, and
			// nothing good could come of going on.
			panic("the service cannot return to its own identity: " + err.Error())
		}
	}()
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token); err != nil {
		return "", err
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}
