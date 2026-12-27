package oslinux

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/packaging/linux"
)

// Unit is the name of the service.
const Unit = "kudurru-agent.service"

const (
	scriptName    = "restore-dns.sh"
	packageScript = "/usr/lib/kudurru-agent/" + scriptName

	systemctlPath  = "/usr/bin/systemctl"
	udevadmPath    = "/usr/bin/udevadm"
	networkctlPath = "/usr/bin/networkctl"
	serviceTime    = time.Minute // for one call: a start waits until the agent answers
)

// Serve is the service: it returns when ctx ends, and calls up when it answers. healthy is
// for the watchdog.
type Serve func(ctx context.Context, up func(healthy func(context.Context) error)) error

// Host runs serve as the service. systemd gets to know when it answers and, as long as it
// does, that it still does. Started by anybody else, it just runs.
func Host(ctx context.Context, serve Serve) error {
	n := notifier{socket: os.Getenv("NOTIFY_SOCKET")}
	if usec, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64); err == nil && usec > 0 {
		if pid := os.Getenv("WATCHDOG_PID"); pid == "" || pid == strconv.Itoa(os.Getpid()) {
			n.watchdog = time.Duration(usec) * time.Microsecond
		}
	}
	return n.host(ctx, serve)
}

// notifier speaks the protocol of sd_notify(3).
type notifier struct {
	socket   string        // empty without systemd
	watchdog time.Duration // 0 without one
}

func (n notifier) host(ctx context.Context, serve Serve) error {
	stopping := func() { _ = n.say("STOPPING=1") }
	withdraw := context.AfterFunc(ctx, stopping)
	err := serve(ctx, func(healthy func(context.Context) error) {
		_ = n.say("READY=1") // systemd ends a service that did not say so
		if n.watchdog > 0 {
			go n.watch(ctx, healthy)
		}
	})
	if withdraw() && ctx.Err() != nil {
		stopping() // serve was faster than the function above
	}
	return err
}

func (n notifier) say(what string) error {
	if n.socket == "" {
		return nil
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: n.socket, Net: "unixgram"}) // "@" is an abstract name
	if err != nil {
		return err
	}
	_, err = c.Write([]byte(what))
	return errors.Join(err, c.Close())
}

// watch tells systemd three times per period that the agent answers. When it does not, it
// says nothing, and systemd starts it again.
func (n notifier) watch(ctx context.Context, healthy func(context.Context) error) {
	every := n.watchdog / 3
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		check, cancel := context.WithTimeout(ctx, every)
		if healthy(check) == nil {
			_ = n.say("WATCHDOG=1")
		}
		cancel()
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

// Register makes systemd start the program at every boot, and now.
func Register(ctx context.Context, program string) error { return thisSystem().register(ctx, program) }

// Stop ends the service. It starts again at the next boot. One that does not run, or does
// not exist, is a success.
func Stop(ctx context.Context) error { return thisSystem().stop(ctx) }

// Unregister removes the service and the program. packaged is true when a package has
// installed them; then the service is only turned off, and the package has to be removed.
func Unregister(ctx context.Context) (packaged bool, err error) {
	return thisSystem().unregister(ctx)
}

// services is systemd, and with other fields that of a test.
type services struct {
	root       string // of the paths
	systemctl  func(ctx context.Context, args ...string) error
	reloadUdev func(ctx context.Context) error
	reloadNet  func(ctx context.Context) error
	relabel    func(ctx context.Context, path string) error
}

func thisSystem() services {
	return services{root: "/", systemctl: systemctl, reloadUdev: reloadUdev, reloadNet: reloadNet, relabel: relabel}
}

func systemctl(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, serviceTime)
	defer cancel()
	c := exec.CommandContext(ctx, systemctlPath, args...) //nolint:gosec // G204: a fixed program and words of this file
	c.Env = []string{}
	return said("systemctl "+args[0], c)
}

func reloadUdev(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, serviceTime)
	defer cancel()
	c := exec.CommandContext(ctx, udevadmPath, "control", "--reload")
	c.Env = []string{}
	return said("udevadm", c)
}

func reloadNet(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, serviceTime)
	defer cancel()
	c := exec.CommandContext(ctx, networkctlPath, "reload")
	c.Env = []string{}
	return said("networkctl", c)
}

// said runs a program and puts what it wrote into its error.
func said(what string, c *exec.Cmd) error {
	out, err := c.CombinedOutput()
	if err == nil {
		return nil
	}
	text, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return fmt.Errorf("%s: %w: %.300s", what, err, text)
}

func (s services) at(path string) string { return filepath.Join(s.root, path) }

func (s services) there(path string) bool {
	_, err := os.Lstat(s.at(path))
	return err == nil
}

// errNoSystemd is for a system with another service manager, or a container.
var errNoSystemd = errors.New("systemd does not run here")

func (s services) running() bool { return s.there("/run/systemd/system") }

// installed is a file that Register writes. An optional one belongs to a program that this
// system may not have; its folder says so.
type installed struct {
	path, content string
	mode          uint32
	optional      bool
}

func installedFiles(program string) []installed {
	script := filepath.Join(ProgramDir, scriptName)
	unit := strings.NewReplacer(packageProgram, program, packageScript, script).Replace(linux.Unit)
	return []installed{
		{path: script, content: linux.Restore, mode: 0o755},
		{path: "/etc/systemd/system/" + Unit, content: unit, mode: 0o644},
		{path: "/etc/udev/rules.d/80-kudurru-agent.rules", content: linux.Devices, mode: 0o644, optional: true},
		{path: "/etc/systemd/network/00-kudurru-agent.network", content: linux.Network, mode: 0o644, optional: true},
	}
}

func (s services) register(ctx context.Context, program string) error {
	if !s.running() {
		return fmt.Errorf("%w. The program is installed; start \"%s run\" as root at every boot", errNoSystemd, program)
	}
	if program != packageProgram {
		if err := s.relabel(ctx, s.at(program)); err != nil {
			return fmt.Errorf("the SELinux label of the program: %w", err)
		}
		for _, f := range installedFiles(program) {
			if _, err := os.Stat(filepath.Dir(s.at(f.path))); err != nil && f.optional {
				continue
			}
			if err := put(s.at(f.path), original{Content: []byte(f.content), Mode: f.mode}); err != nil {
				return err
			}
			if err := s.relabel(ctx, s.at(f.path)); err != nil {
				return fmt.Errorf("the SELinux label of %s: %w", f.path, err)
			}
		}
	}
	if err := s.reload(ctx); err != nil {
		return err
	}
	if err := s.systemctl(ctx, "enable", Unit); err != nil {
		return err
	}
	return s.systemctl(ctx, "restart", Unit)
}

// reload makes systemd read the files again. That NetworkManager and systemd-networkd stay
// away from the agent's link is worth no failure: Findings reports it.
func (s services) reload(ctx context.Context) error {
	_ = s.reloadUdev(ctx)
	if s.systemctl(ctx, "is-active", "systemd-networkd.service") == nil {
		_ = s.reloadNet(ctx)
	}
	return s.systemctl(ctx, "daemon-reload")
}

func (s services) known() bool {
	return s.running() && (s.there(packageUnit) || s.there("/etc/systemd/system/"+Unit))
}

func (s services) stop(ctx context.Context) error {
	if !s.known() {
		return nil
	}
	return s.systemctl(ctx, "stop", Unit)
}

func (s services) unregister(ctx context.Context) (packaged bool, err error) {
	packaged = s.there(packageUnit)
	if s.known() {
		if err := cmp.Or(s.systemctl(ctx, "stop", Unit), s.systemctl(ctx, "disable", Unit)); err != nil {
			return packaged, err
		}
	}
	var errs []error
	remove := func(path string) {
		if err := os.Remove(s.at(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	program := filepath.Join(ProgramDir, ProgramName)
	for _, f := range installedFiles(program) {
		remove(f.path)
	}
	remove(program)
	for _, dir := range []string{ProgramDir, filepath.Dir(ProgramDir)} {
		// Something else in there is not ours to delete.
		_ = os.Remove(s.at(dir))
	}
	if s.running() {
		errs = append(errs, s.reload(ctx))
		_ = s.systemctl(ctx, "reset-failed", Unit) // one that is not known any more is fine
	}
	return packaged, errors.Join(errs...)
}
