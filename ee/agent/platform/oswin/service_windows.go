package oswin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

// ServiceName is the name of the service.
const ServiceName = "KudurruAgent"

const (
	serviceTitle = "Kudurru Agent"
	serviceAbout = "Sends the DNS queries of this computer to its own Kudurru server."

	starts = 30 * time.Second // how long the service may need to answer
	stops  = 20 * time.Second // and to put DNS back; then it ends without
	kills  = 10 * time.Second // after that it is ended
)

// recovery is what Windows does when the service has failed (dev-docs/device-agent.md 12).
func recovery() []mgr.RecoveryAction {
	var out []mgr.RecoveryAction
	for _, d := range restarts {
		out = append(out, mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: d})
	}
	return out
}

// Serve is the service: it returns when ctx ends, and calls up when it answers. healthy is
// for the watchdog.
type Serve func(ctx context.Context, up func(healthy func(context.Context) error)) error

// IsService reports whether Windows started this program as a service, and not a person.
func IsService() (bool, error) { return svc.IsWindowsService() }

// Host runs serve as the service.
func Host(ctx context.Context, serve Serve) error {
	h := &host{ctx: ctx, serve: serve}
	return errors.Join(svc.Run(ServiceName, h), h.err)
}

type host struct {
	ctx   context.Context
	serve Serve
	err   error
}

// Execute implements svc.Handler.
func (h *host) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (specific bool, code uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: millis(starts)}
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	up, ended := make(chan struct{}, 1), make(chan error, 1)
	go func() {
		ended <- h.serve(ctx, func(healthy func(context.Context) error) {
			up <- struct{}{}
			go func() {
				if err := desktop.Watch(ctx, healthy); err != nil {
					// It does not answer any more, so it cannot be asked to end. Windows starts
					// it again.
					os.Exit(1)
				}
			}()
		})
	}()
	now := svc.Status{State: svc.StartPending, WaitHint: millis(starts)}
	for {
		select {
		case <-up:
			now = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			status <- now
			if len(args) > 0 {
				go recoverable(args[0])
			}
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- now
			case svc.Stop, svc.Shutdown:
				cancel()
				h.err = h.leave(ended, status)
				return false, 0 // asked to, so it is no failure and no reason to start again
			}
		case h.err = <-ended:
			if h.err != nil {
				return true, 1
			}
			return false, 0
		}
	}
}

// leave waits for the end and keeps telling Windows that it goes on.
func (h *host) leave(ended <-chan error, status chan<- svc.Status) error {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for n := uint32(1); ; n++ {
		status <- svc.Status{State: svc.StopPending, CheckPoint: n, WaitHint: millis(10 * time.Second)}
		select {
		case err := <-ended:
			return err
		case <-t.C:
		}
		if time.Duration(n)*time.Second > stops {
			return errors.New("the service did not end in time")
		}
	}
}

func millis(d time.Duration) uint32 { return uint32(d.Milliseconds()) } //nolint:gosec // G115: seconds

// isServer reports whether this is a Windows for servers.
func isServer() bool {
	const workstation = 1 // VER_NT_WORKSTATION
	return windows.RtlGetVersion().ProductType != workstation
}

// ErrServer refuses an installation that nobody has confirmed (15.2, ALLOW_SERVER).
var ErrServer = errors.New("this is a Windows Server; the agent would change DNS for all its services and users. To allow that, install with --allow-server 1 or with the installer property ALLOW_SERVER=1")

// Allowed gives ErrServer on a Windows for servers without the permission.
func Allowed(server bool) error {
	if isServer() && !server {
		return ErrServer
	}
	return nil
}

// Register makes Windows start the program at every boot, and now. The installer package
// does that itself; packaged leaves only what it cannot do.
func Register(ctx context.Context, program string, packaged bool) error {
	return register(ctx, ServiceName, program, packaged)
}

func register(ctx context.Context, name, program string, packaged bool) (err error) {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("the services of Windows: %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(name)
	made := false
	switch {
	case err == nil:
	case packaged || !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return fmt.Errorf("the service: %w", err)
	default:
		s, err = m.CreateService(name, program, mgr.Config{
			StartType: mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal, DisplayName: serviceTitle, Description: serviceAbout, Dependencies: []string{dnsClient},
		}, "run")
		if err != nil {
			return fmt.Errorf("the service cannot be registered: %w", err)
		}
		made = true
	}
	defer func() { _ = s.Close() }()
	if !made && !packaged {
		c, err := s.Config()
		if err != nil {
			return err
		}
		c.StartType, c.BinaryPathName, c.ServiceStartName, c.DisplayName, c.Description, c.Dependencies = mgr.StartAutomatic, `"`+program+`" run`, "LocalSystem", serviceTitle, serviceAbout, []string{dnsClient}
		if err := s.UpdateConfig(c); err != nil {
			return fmt.Errorf("the service cannot be changed: %w", err)
		}
	}
	if err := failures(s); err != nil {
		return err
	}
	if packaged {
		return nil
	}
	if !made {
		if err := stop(ctx, m, name); err != nil {
			return err
		}
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("the service does not start: %w", err)
	}
	return await(ctx, s, svc.Running, starts)
}

// failures sets what Windows does when the service has failed.
func failures(s *mgr.Service) error {
	const day = 24 * 60 * 60
	if err := s.SetRecoveryActions(recovery(), day); err != nil {
		return fmt.Errorf("the recovery of the service cannot be set: %w", err)
	}
	// Also when the program ends by itself with an error.
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("the recovery of the service cannot be set: %w", err)
	}
	return nil
}

// recoverable gives the running service its recovery back. Windows Installer registers the
// old service again when an upgrade fails, and knows nothing of what "install" had added:
// the next crash would leave a closed group without DNS until somebody restarts Windows.
// Whatever else an administrator has set stays.
func recoverable(name string) {
	m, err := mgr.Connect()
	if err != nil {
		return
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(name)
	if err != nil {
		return
	}
	defer func() { _ = s.Close() }()
	if have, err := s.RecoveryActions(); err == nil && len(have) == 0 {
		_ = failures(s)
	}
}

var errSlow = errors.New("the service takes too long")

func await(ctx context.Context, s *mgr.Service, want svc.State, limit time.Duration) error {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errSlow)
	defer cancel()
	for {
		now, err := s.Query()
		if err != nil {
			return err
		}
		if now.State == want {
			return nil
		}
		if want == svc.Running && now.State == svc.Stopped {
			return fmt.Errorf("the service has ended with the code %d", now.Win32ExitCode)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Stop ends the service. It starts again at the next boot. One that does not run, or does
// not exist, is a success.
func Stop(ctx context.Context) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("the services of Windows: %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	return stop(ctx, m, ServiceName)
}

func stop(ctx context.Context, m *mgr.Mgr, name string) error {
	s, err := m.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the service: %w", err)
	}
	defer func() { _ = s.Close() }()
	now, err := s.Control(svc.Stop)
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE):
		return nil
	case err == nil && now.State == svc.Stopped:
		return nil
	case err == nil:
		if err = await(ctx, s, svc.Stopped, stops+kills); err == nil {
			return nil
		}
	}
	// It hangs, or it is just starting and takes no orders. Windows would start it again
	// after its end, so for that time there is no recovery.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := s.ResetRecoveryActions(); err != nil {
		return fmt.Errorf("the service does not stop: %w", err)
	}
	defer func() { _ = failures(s) }()
	if now, err = s.Query(); err != nil {
		return err
	}
	if now.ProcessId != 0 {
		if err := terminate(now.ProcessId); err != nil {
			return fmt.Errorf("the service does not stop: %w", err)
		}
	}
	return await(ctx, s, svc.Stopped, kills)
}

func terminate(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return windows.TerminateProcess(h, 1)
}

// Unregister removes the service and the program. Those of an installer package stay, and
// product is its code: Windows could not remove a package whose program is missing.
func Unregister(ctx context.Context) (product string, err error) {
	if product = packageOf(registry.LOCAL_MACHINE); product != "" {
		return product, nil
	}
	if err := unregister(ctx, ServiceName); err != nil {
		return "", err
	}
	folder, err := programFolder()
	if err != nil {
		return "", err
	}
	return "", removeProgram(folder)
}

// keyPackage is where the installer package writes what it has to remember (agent.wxs).
const keyPackage = `SOFTWARE\Kudurru\Agent`

var productCode = regexp.MustCompile(`^\{[0-9A-F]{8}(-[0-9A-F]{4}){3}-[0-9A-F]{12}\}$`)

// packageOf returns the product code of the installer package, or "".
func packageOf(root registry.Key) string {
	k, err := registry.OpenKey(root, keyPackage, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	code, _, err := k.GetStringValue("Product")
	if err != nil || !productCode.MatchString(code) {
		return ""
	}
	return code
}

func unregister(ctx context.Context, name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("the services of Windows: %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	if err := stop(ctx, m, name); err != nil {
		return err
	}
	s, err := m.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return fmt.Errorf("the service cannot be removed: %w", err)
	}
	return nil
}
