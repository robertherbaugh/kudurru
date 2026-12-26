package oswin

import (
	"errors"
	"fmt"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Every library comes from the system folder (11.10, rule 4 of dev-docs/device-agent.md).
var (
	advapi32            = windows.NewLazySystemDLL("advapi32.dll")
	procRegCreateKeyEx  = advapi32.NewProc("RegCreateKeyExW")
	ntdll               = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryKey      = ntdll.NewProc("NtQueryKey")
	userenv             = windows.NewLazySystemDLL("userenv.dll")
	procRefreshPolicyEx = userenv.NewProc("RefreshPolicyEx")
	dnsapi              = windows.NewLazySystemDLL("dnsapi.dll")
	procFlushResolver   = dnsapi.NewProc("DnsFlushResolverCache")
)

const (
	dnsClient     = "Dnscache"
	keyDNSClient  = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters`
	keyPolicies   = `SOFTWARE\Policies`
	keyLocalRules = keyDNSClient + `\DnsPolicyConfig`
	keyGroupRules = keyPolicies + `\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`

	ruleComment = "Written by the Kudurru Agent and removed when it stops."
)

// hive is the registry of rules. Tests point it at a key of the user.
type hive struct {
	root  registry.Key
	paths map[place]string
	call  func(place) error // tells the DNS client; tests have none to tell
}

func machineHive() *hive {
	return &hive{root: registry.LOCAL_MACHINE, paths: map[place]string{local: keyLocalRules, policy: keyGroupRules}, call: tellClient}
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_KEY_DELETED)
}

func (h *hive) read(at place) (rules, error) {
	parent, err := registry.OpenKey(h.root, h.paths[at], registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if missing(err) {
		return rules{}, nil
	}
	if err != nil {
		return rules{}, err
	}
	defer func() { _ = parent.Close() }()
	ids, err := parent.ReadSubKeyNames(-1)
	if err != nil {
		return rules{}, err
	}
	out := rules{exists: true}
	for _, id := range ids {
		r, err := readRule(parent, id)
		switch {
		case missing(err): // deleted in between
		case err != nil:
			return rules{}, err
		default:
			out.list = append(out.list, r)
		}
	}
	return out, nil
}

// readRule reads a rule. What is not there stays empty: others write other values, and a
// rule of the agent that it did not finish differs from the one it wants.
func readRule(parent registry.Key, id string) (rule, error) {
	k, err := registry.OpenKey(parent, id, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return rule{}, err
	}
	defer func() { _ = k.Close() }()
	r := rule{ID: id}
	if r.Names, _, err = k.GetStringsValue("Name"); errors.Is(err, registry.ErrUnexpectedType) {
		one, _, _ := k.GetStringValue("Name")
		r.Names = []string{one}
	}
	r.Servers, _, _ = k.GetStringValue("GenericDNSServers")
	r.Title, _, _ = k.GetStringValue("DisplayName")
	options, _, _ := k.GetIntegerValue("ConfigOptions")
	version, _, _ := k.GetIntegerValue("Version")
	r.Options, r.Version = uint32(options), uint32(version) //nolint:gosec // G115: a larger one is not the agent's
	if r.ours() {
		r.Life = lifeOf(k)
	}
	return r, nil
}

// lifeOf asks whether a key is volatile. The interface for that is documented for drivers
// and has the same form for programs; without an answer the table keeps count itself.
func lifeOf(k registry.Key) life {
	const keyFlagsInformation, volatile = 5, 1
	var info struct{ wow64, flags, control uint32 }
	var size uint32
	if procNtQueryKey.Find() != nil {
		return lifeUnknown
	}
	status, _, _ := procNtQueryKey.Call(uintptr(k), keyFlagsInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), uintptr(unsafe.Pointer(&size))) //nolint:gosec // G103: the arguments of the call
	switch {
	case status != 0:
		return lifeUnknown
	case info.flags&volatile != 0:
		return lifeBoot
	default:
		return lifeEver
	}
}

func (h *hive) write(at place, r rule) error {
	parent, _, err := registry.CreateKey(h.root, h.paths[at], registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	k, err := createKey(parent, r.ID, r.Life == lifeBoot)
	if err != nil {
		return err
	}
	defer func() { _ = k.Close() }()
	return errors.Join(
		k.SetDWordValue("Version", r.Version),
		k.SetStringsValue("Name", r.Names),
		k.SetStringValue("GenericDNSServers", r.Servers),
		k.SetDWordValue("ConfigOptions", r.Options),
		k.SetStringValue("DisplayName", r.Title),
		k.SetStringValue("Comment", ruleComment),
		k.SetStringValue("IPSECCARestriction", ""),
	)
}

// createKey makes a key that ends with this start of Windows if volatile is true. Package
// registry makes only the other kind.
func createKey(parent registry.Key, name string, volatile bool) (registry.Key, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	var options uintptr
	if volatile {
		options = 1 // REG_OPTION_VOLATILE
	}
	var k windows.Handle
	code, _, _ := procRegCreateKeyEx.Call(uintptr(parent), uintptr(unsafe.Pointer(path)), 0, 0, options, registry.SET_VALUE|registry.QUERY_VALUE|registry.WOW64_64KEY, 0, uintptr(unsafe.Pointer(&k)), 0) //nolint:gosec // G103: the arguments of the call
	if code != 0 {
		return 0, windows.Errno(code)
	}
	return registry.Key(k), nil
}

func (h *hive) remove(at place, id string) error {
	parent, err := registry.OpenKey(h.root, h.paths[at], registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if missing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if err := registry.DeleteKey(parent, id); err != nil && !missing(err) {
		return err
	}
	return nil
}

func (h *hive) removeEmpty(at place) error {
	k, err := registry.OpenKey(h.root, h.paths[at], registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if missing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := k.Stat()
	_ = k.Close()
	if err != nil || info.SubKeyCount != 0 || info.ValueCount != 0 {
		return err
	}
	if err := registry.DeleteKey(h.root, h.paths[at]); err != nil && !missing(err) {
		return err
	}
	return nil
}

func (h *hive) tell(at place) error { return h.call(at) }

// tellClient makes the DNS client read the rules again and drop what it knows.
func tellClient(at place) error {
	return inform(func() error {
		if at != policy {
			return nil
		}
		const machine, force = 1, 1
		if err := procRefreshPolicyEx.Find(); err != nil {
			return err
		}
		if ok, _, err := procRefreshPolicyEx.Call(machine, force); ok == 0 {
			return fmt.Errorf("the group policy cannot be read again: %w", err)
		}
		return nil
	}, readRules, flush)
}

// readRules sends the DNS client the message to read its settings again.
func readRules() error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseServiceHandle(scm) }()
	name, err := windows.UTF16PtrFromString(dnsClient)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_PAUSE_CONTINUE)
	if err != nil {
		return fmt.Errorf("the DNS client of Windows: %w", err)
	}
	s := &mgr.Service{Name: dnsClient, Handle: h}
	defer func() { _ = s.Close() }()
	now, err := s.Control(svc.ParamChange)
	if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) || err != nil && now.State == svc.Stopped {
		return errNoClient
	}
	if err != nil {
		return fmt.Errorf("the DNS client of Windows does not read its rules again: %w", err)
	}
	return nil
}

func flush() error {
	if err := procFlushResolver.Find(); err != nil {
		return err
	}
	if ok, _, err := procFlushResolver.Call(); ok == 0 {
		return fmt.Errorf("the DNS cache of Windows cannot be emptied: %w", err)
	}
	return nil
}
