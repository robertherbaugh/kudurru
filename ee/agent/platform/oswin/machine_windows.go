package oswin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

var (
	procTCPTable = iphlpapi.NewProc("GetExtendedTcpTable")
	procUDPTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

// oldest is the first build of Windows that the agent runs on: Windows 10 22H2.
const oldest = 19045

func build() uint32 {
	_, _, n := windows.RtlGetNtVersionNumbers()
	return n
}

func (s *system) Facts() platform.Facts {
	host, _ := os.Hostname()
	major, minor, n := windows.RtlGetNtVersionNumbers()
	return platform.Facts{Hostname: host, OSVersion: fmt.Sprintf("%d.%d.%d", major, minor, n), BootID: bootID(registry.LOCAL_MACHINE, keyService)}
}

const keyService = `SYSTEM\CurrentControlSet\Services\` + ServiceName

// bootID names this start of Windows, or is empty while there is no service, below whose
// key it is. Windows documents no name of its own, and the counter of its prefetcher is
// missing where that is switched off. So whoever asks first writes one into a key that ends
// with Windows, as the rule of an open group does.
func bootID(root registry.Key, service string) string {
	parent, err := registry.OpenKey(root, service, registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer func() { _ = parent.Close() }()
	k, err := createKey(parent, "Boot", true)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	if id, _, err := k.GetStringValue("ID"); err == nil && id != "" {
		return id
	}
	if k.SetStringValue("ID", rand.Text()) != nil {
		return ""
	}
	id, _, _ := k.GetStringValue("ID")
	return id
}

func (s *system) MachineID() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", fmt.Errorf("the identity of this installation of Windows cannot be read: %w", err)
	}
	defer func() { _ = k.Close() }()
	id, _, err := k.GetStringValue("MachineGuid")
	if err == nil && strings.TrimSpace(id) == "" {
		err = errors.New("it is empty")
	}
	if err != nil {
		return "", fmt.Errorf("the identity of this installation of Windows cannot be read: %w", err)
	}
	return strings.TrimSpace(id), nil
}

// sealFlags: the key belongs to the machine and not to an account, because the service and
// an administrator both need it. The rights of the state folder keep others away.
const sealFlags = windows.CRYPTPROTECT_LOCAL_MACHINE | windows.CRYPTPROTECT_UI_FORBIDDEN

func (s *system) Seal(plain []byte) ([]byte, error) {
	return crypt(plain, func(in, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, nil, 0, nil, sealFlags, out)
	})
}

func (s *system) Open(sealed []byte) ([]byte, error) {
	return crypt(sealed, func(in, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, nil, 0, nil, sealFlags, out)
	})
}

func crypt(b []byte, f func(in, out *windows.DataBlob) error) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("there is nothing to protect")
	}
	in, out := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}, windows.DataBlob{} //nolint:gosec // G115: a small file
	if err := f(&in, &out); err != nil {
		return nil, fmt.Errorf("the data protection of Windows: %w", err)
	}
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data))) }() //nolint:gosec // G103: a structure of the system
	return bytes.Clone(unsafe.Slice(out.Data, out.Size)), nil                             //nolint:gosec // G103: a structure of the system
}

// Flush implements platform.OS.
func (s *system) Flush(context.Context) error { return flush() }

// Listen binds exclusively. Without that option another program could take the same
// address and get a part of the queries (12 of dev-docs/device-agent.md).
func (s *system) Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	pc, l, err := platform.ListenLoopback(ctx, &net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		return control(c, func(h windows.Handle) error {
			const exclusive = ^windows.SO_REUSEADDR // SO_EXCLUSIVEADDRUSE
			return windows.SetsockoptInt(h, windows.SOL_SOCKET, exclusive, 1)
		})
	}}, at)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.taken[at.Addr()] = true
	} else {
		delete(s.taken, at.Addr())
		s.stub = at
	}
	return pc, l, err
}

func control(c syscall.RawConn, f func(windows.Handle) error) error {
	var inner error
	err := c.Control(func(fd uintptr) { inner = f(windows.Handle(fd)) })
	return errors.Join(err, inner)
}

// Dial sends through one interface, whatever the routes say. Nothing else is needed to
// get past the agent's own steering: that concerns names, and this takes an address.
// Loopback, where another resolver of this machine may be, is on none of the interfaces.
func (s *system) Dial(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{}
	if link != 0 && !to.Addr().IsLoopback() {
		d.Control = func(network, _ string, c syscall.RawConn) error {
			return control(c, func(h windows.Handle) error {
				const unicastIF = 31                 // IP_UNICAST_IF and IPV6_UNICAST_IF
				if strings.HasSuffix(network, "6") { // Go says which one it uses
					return windows.SetsockoptInt(h, windows.IPPROTO_IPV6, unicastIF, link)
				}
				return windows.SetsockoptInt(h, windows.IPPROTO_IP, unicastIF, int(int32(swap(uint32(link))))) //nolint:gosec // G115: the same bits
			})
		}
	}
	return d.DialContext(ctx, network, to.String())
}

// sockets lists who listens on UDP and TCP over IPv4.
func sockets() []socket {
	const udpOwnerPID, tcpOwnerPIDListener = 1, 3
	var out []socket
	at := func(addr, port uint32) netip.AddrPort {
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte(binary.LittleEndian.AppendUint32(nil, addr))), uint16(swap(port)>>16)) //nolint:gosec // G115: the upper half is the port
	}
	for _, r := range tableOf[struct{ addr, port, pid uint32 }](procUDPTable, udpOwnerPID) {
		out = append(out, socket{at(r.addr, r.port), r.pid})
	}
	for _, r := range tableOf[struct{ state, addr, port, remote, remotePort, pid uint32 }](procTCPTable, tcpOwnerPIDListener) {
		out = append(out, socket{at(r.addr, r.port), r.pid})
	}
	return out
}

// tableOf reads a table of iphlpapi.dll: a number of rows and the rows.
func tableOf[T any](proc *windows.LazyProc, class uintptr) []T {
	if proc.Find() != nil {
		return nil
	}
	size := uint32(16 << 10)
	for range 5 {
		b := make([]uint32, size/4+1)
		code, _, _ := proc.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, class, 0) //nolint:gosec // G103: a structure of the system
		switch windows.Errno(code) {
		case windows.ERROR_SUCCESS:
			var row T
			words := int(unsafe.Sizeof(row) / 4)
			n := min(int(b[0]), (len(b)-1)/words)
			if n == 0 {
				return nil
			}
			return append([]T(nil), unsafe.Slice((*T)(unsafe.Pointer(&b[1])), n)...) //nolint:gosec // G103: a structure of the system
		case windows.ERROR_INSUFFICIENT_BUFFER:
		default:
			return nil
		}
	}
	return nil
}

// nameOf is the name of a process as its user knows it: the description in its file,
// or the name of the file.
func nameOf(pid uint32) string {
	if pid == 4 {
		return "Windows"
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name)) //nolint:gosec // G115: it fits
	if err := windows.QueryFullProcessImageName(h, 0, &name[0], &size); err != nil {
		return ""
	}
	return description(windows.UTF16ToString(name[:size]))
}

// description reads what a program file says about itself, if no user can have written that.
func description(file string) string {
	short := file[strings.LastIndexByte(file, '\\')+1:]
	if !trustedFile(file, checkPlace) {
		return short
	}
	var ignored windows.Handle
	size, err := windows.GetFileVersionInfoSize(file, &ignored)
	if err != nil || size == 0 || size > 1<<20 {
		return short
	}
	b := make([]byte, size)
	if err := windows.GetFileVersionInfo(file, 0, size, unsafe.Pointer(&b[0])); err != nil { //nolint:gosec // G103: a structure of the system
		return short
	}
	var languages *[2]uint16
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&b[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&languages), &n); err != nil || n < 4 { //nolint:gosec // G103: a structure of the system
		return short
	}
	var text *uint16
	path := fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, languages[0], languages[1])
	if err := windows.VerQueryValue(unsafe.Pointer(&b[0]), path, unsafe.Pointer(&text), &n); err != nil || n < 2 { //nolint:gosec // G103: a structure of the system
		return short
	}
	return windows.UTF16ToString(unsafe.Slice(text, min(n, 256))) //nolint:gosec // G103: a structure of the system
}
