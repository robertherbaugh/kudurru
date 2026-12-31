package oswin

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

var (
	iphlpapi             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIPNetEntry2   = iphlpapi.NewProc("GetIpNetEntry2")
	procResolveIPNet     = iphlpapi.NewProc("ResolveIpNetEntry2")
	powrprof             = windows.NewLazySystemDLL("powrprof.dll")
	procRegisterSuspend  = powrprof.NewProc("PowerRegisterSuspendResumeNotification")
	procUnregisterResume = powrprof.NewProc("PowerUnregisterSuspendResumeNotification")
)

// adapters reads all interfaces with the DNS servers that they got.
func adapters() ([]adapter, error) {
	const flags = windows.GAA_FLAG_SKIP_UNICAST | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST
	size := uint32(32 << 10)
	for range 5 {
		b := make([]uint64, (size+7)/8)                               // aligned for the structures
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0])) //nolint:gosec // G103: a structure of the system
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		switch {
		case err == nil:
			var out []adapter
			for a := first; a != nil; a = a.Next {
				out = append(out, readAdapter(a))
			}
			return out, nil
		case errors.Is(err, windows.ERROR_NO_DATA):
			return nil, nil
		case !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW):
			return nil, fmt.Errorf("the network adapters cannot be read: %w", err)
		}
	}
	return nil, errors.New("the network adapters keep changing")
}

func readAdapter(a *windows.IpAdapterAddresses) adapter {
	out := adapter{
		Index:       int(a.IfIndex),
		ID:          windows.BytePtrToString(a.AdapterName),
		Name:        windows.UTF16PtrToString(a.FriendlyName),
		Description: windows.UTF16PtrToString(a.Description),
		Type:        a.IfType,
		Tunnel:      a.TunnelType,
		Up:          a.OperStatus == windows.IfOperStatusUp,
		LUID:        a.Luid,
		Metric4:     a.Ipv4Metric,
		Metric6:     a.Ipv6Metric,
		DHCP:        address(a.Dhcpv4Server.Sockaddr),
	}
	if out.Index == 0 {
		out.Index = int(a.Ipv6IfIndex)
	}
	for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
		if at := address(d.Address.Sockaddr); at.IsValid() {
			out.Resolvers = append(out.Resolvers, at)
		}
	}
	if s := windows.UTF16PtrToString(a.DnsSuffix); s != "" {
		out.Suffixes = append(out.Suffixes, s)
	}
	for s := a.FirstDnsSuffix; s != nil; s = s.Next {
		out.Suffixes = append(out.Suffixes, windows.UTF16ToString(s.String[:]))
	}
	return out
}

// address reads a socket address of Windows. The zone of a link-local one is the index of
// its interface.
func address(a *syscall.RawSockaddrAny) netip.Addr {
	if a == nil {
		return netip.Addr{}
	}
	switch a.Addr.Family {
	case windows.AF_INET:
		return netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(a)).Addr) //nolint:gosec // G103: a structure of the system
	case windows.AF_INET6:
		in6 := (*windows.RawSockaddrInet6)(unsafe.Pointer(a)) //nolint:gosec // G103: a structure of the system
		at := netip.AddrFrom16(in6.Addr)
		if in6.Scope_id != 0 && at.IsLinkLocalUnicast() {
			at = at.WithZone(fmt.Sprint(in6.Scope_id))
		}
		return at
	default:
		return netip.Addr{}
	}
}

// routes reads the routes for everything and for its halves; no other matters here. Windows
// adds the metric of the interface to that of the route.
func routes(adapters []adapter) ([]route, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_UNSPEC, &table); err != nil {
		return nil, fmt.Errorf("the routes cannot be read: %w", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(table)) //nolint:gosec // G103: a structure of the system
	var out []route
	for _, r := range table.Rows() {
		to := address((*syscall.RawSockaddrAny)(unsafe.Pointer(&r.DestinationPrefix.Prefix))) //nolint:gosec // G103: a structure of the system
		i := slices.IndexFunc(adapters, func(a adapter) bool { return a.LUID == r.InterfaceLuid })
		if !to.IsValid() || r.DestinationPrefix.PrefixLength > 1 || i < 0 {
			continue
		}
		metric := adapters[i].Metric4
		if to.Is6() {
			metric = adapters[i].Metric6
		}
		out = append(out, route{
			Index: adapters[i].Index, To: netip.PrefixFrom(to.WithZone(""), int(r.DestinationPrefix.PrefixLength)),
			Gateway: address((*syscall.RawSockaddrAny)(unsafe.Pointer(&r.NextHop))), Metric: r.Metric + metric, //nolint:gosec // G103: a structure of the system
		})
	}
	return out, nil
}

// neighbor is MIB_IPNET_ROW2.
type neighbor struct {
	address  windows.RawSockaddrInet
	index    uint32
	luid     uint64
	hardware [32]byte
	length   uint32
	state    uint32
	flags    uint32
	reach    uint32
}

// hardware is the hardware address of the gateway of a route. Windows knows it after the
// first packet; before that it asks the network, for one second at most.
func hardware(r route) string {
	if errors.Join(procGetIPNetEntry2.Find(), procResolveIPNet.Find()) != nil {
		return ""
	}
	row := neighbor{index: uint32(r.Index)} //nolint:gosec // G115: it was one
	at := r.Gateway.WithZone("")
	if at.Is4() {
		in := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.address)) //nolint:gosec // G103: a structure of the system
		in.Family, in.Addr = windows.AF_INET, at.As4()
	} else {
		in := (*windows.RawSockaddrInet6)(unsafe.Pointer(&row.address)) //nolint:gosec // G103: a structure of the system
		in.Family, in.Addr = windows.AF_INET6, at.As16()
		if at.IsLinkLocalUnicast() {
			in.Scope_id = row.index // the router of an IPv6-only network has such an address
		}
	}
	read := func(row *neighbor) string {
		if row.length == 0 || int(row.length) > len(row.hardware) {
			return ""
		}
		return fmt.Sprintf("%x", row.hardware[:row.length])
	}
	if code, _, _ := procGetIPNetEntry2.Call(uintptr(unsafe.Pointer(&row))); code == 0 && read(&row) != "" { //nolint:gosec // G103: a structure of the system
		return read(&row)
	}
	answer := make(chan string, 1)
	go func() {
		if code, _, _ := procResolveIPNet.Call(uintptr(unsafe.Pointer(&row)), 0); code != 0 { //nolint:gosec // G103: a structure of the system
			answer <- ""
			return
		}
		answer <- read(&row)
	}()
	select {
	case mac := <-answer:
		return mac
	case <-time.After(time.Second):
		return ""
	}
}

func (s *system) Network(context.Context) (platform.Network, error) {
	a, err := adapters()
	if err != nil {
		return platform.Network{}, err
	}
	r, err := routes(a)
	if err != nil {
		return platform.Network{}, err
	}
	return platform.Network{ID: networkID(a, r, hardware), Links: links(a, r, s.table.others())}, nil
}

// watchers are the parts of the program that want to know what changes. Windows calls
// one function for all of them, because a function for its calls can never be freed.
var watchers struct {
	mu   sync.Mutex
	all  map[*desktop.Events]struct{}
	once sync.Once
	net  uintptr
	wake uintptr
}

func announce(k platform.EventKind) uintptr {
	watchers.mu.Lock()
	defer watchers.mu.Unlock()
	for e := range watchers.all {
		e.Emit(k)
	}
	return 0
}

// watchSystem reports changes of the network and the end of sleep to e until stop.
func watchSystem(e *desktop.Events) (stop func(), err error) {
	watchers.once.Do(func() {
		watchers.net = windows.NewCallback(func(_, _ uintptr, _ uint32) uintptr { return announce(platform.EventNetwork) })
		watchers.wake = windows.NewCallback(func(_ uintptr, kind uint32, _ uintptr) uintptr {
			const automatic, byUser = 0x12, 0x7 // PBT_APMRESUMEAUTOMATIC, PBT_APMRESUMESUSPEND
			if kind == automatic || kind == byUser {
				announce(platform.EventWake)
			}
			return 0
		})
	})
	watchers.mu.Lock()
	if watchers.all == nil {
		watchers.all = map[*desktop.Events]struct{}{}
	}
	watchers.all[e] = struct{}{}
	watchers.mu.Unlock()

	var handles []windows.Handle
	var resume uintptr
	stop = func() {
		watchers.mu.Lock()
		delete(watchers.all, e)
		watchers.mu.Unlock()
		// Windows waits for the running calls here, so the lock has to be free.
		for _, h := range handles {
			_ = windows.CancelMibChangeNotify2(h)
		}
		if resume != 0 {
			_, _, _ = procUnregisterResume.Call(resume)
		}
	}
	for _, register := range []func(h *windows.Handle) error{
		func(h *windows.Handle) error {
			return windows.NotifyIpInterfaceChange(windows.AF_UNSPEC, watchers.net, nil, false, h)
		},
		func(h *windows.Handle) error {
			return windows.NotifyUnicastIpAddressChange(windows.AF_UNSPEC, watchers.net, nil, false, h)
		},
		func(h *windows.Handle) error {
			return windows.NotifyRouteChange2(windows.AF_UNSPEC, watchers.net, nil, false, h)
		},
	} {
		var h windows.Handle
		if err := register(&h); err != nil {
			stop()
			return nil, fmt.Errorf("changes of the network are not reported: %w", err)
		}
		handles = append(handles, h)
	}
	const callback = 2 // DEVICE_NOTIFY_CALLBACK
	subscription := struct{ function, context uintptr }{watchers.wake, 0}
	if procRegisterSuspend.Find() == nil {
		if code, _, _ := procRegisterSuspend.Call(callback, uintptr(unsafe.Pointer(&subscription)), uintptr(unsafe.Pointer(&resume))); code != 0 { //nolint:gosec // G103: a structure of the system
			resume = 0 // the network also changes when the machine wakes up
		}
	}
	return stop, nil
}

// watchKey calls changed after every change below a key until ctx ends. A key that is not
// there yet is looked for again.
func watchKey(ctx context.Context, path string, changed func()) {
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(event) }()
	over, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	var wait sync.WaitGroup
	defer func() {
		wait.Wait()
		_ = windows.CloseHandle(over)
	}()
	wait.Go(func() {
		<-ctx.Done()
		_ = windows.SetEvent(over)
	})
	const what = windows.REG_NOTIFY_CHANGE_NAME | windows.REG_NOTIFY_CHANGE_LAST_SET | windows.REG_NOTIFY_THREAD_AGNOSTIC
	for ctx.Err() == nil {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.NOTIFY|registry.WOW64_64KEY)
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Minute):
			}
			continue
		}
		for ctx.Err() == nil {
			// First the order, then the look: nothing gets lost in between.
			if err := windows.RegNotifyChangeKeyValue(windows.Handle(k), true, what, event, true); err != nil {
				break
			}
			changed()
			if n, err := windows.WaitForMultipleObjects([]windows.Handle{over, event}, false, windows.INFINITE); err != nil || n == windows.WAIT_OBJECT_0 {
				break
			}
			select { // the values of a rule come one after the other
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
		_ = k.Close()
	}
}

// values is the content of a key as text, only to see that it differs.
func values(path string) string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return ""
	}
	var out strings.Builder
	for _, name := range names {
		b := make([]byte, 4<<10)
		n, kind, err := k.GetValue(name, b)
		fmt.Fprintf(&out, "%q %d %x %v\n", name, kind, b[:min(n, len(b))], err)
	}
	return out.String()
}

// swap turns the bytes of a number around, for an option that wants the order of the
// network.
func swap(n uint32) uint32 {
	return binary.BigEndian.Uint32(binary.LittleEndian.AppendUint32(nil, n))
}
