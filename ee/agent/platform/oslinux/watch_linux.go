package oslinux

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// Times of the watchers.
const (
	lookEvery  = 30 * time.Second // also when nobody reported anything
	lookSoon   = 2 * time.Second  // while systemd-resolved is away
	lookPause  = 100 * time.Millisecond
	lookLinks  = time.Second     // at the folders with the settings of links, while they matter
	watchAgain = 5 * time.Second // after a watcher failed
	lookLimit  = 20 * time.Second
)

// watch follows the system until Close. The watchers only say that something may have
// changed; what did is found by looking, so a burst of messages costs one look.
func (o *OS) watch() {
	changed := make(chan struct{}, 1)
	wake := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	keep := func(what string, f func(ctx context.Context) error) {
		o.work.Go(func() {
			said := false
			for o.ctx.Err() == nil {
				err := f(o.ctx)
				if o.ctx.Err() == nil && !said {
					o.log.Debug("a watcher of the system ended; it starts again", "watcher", what, "error", err)
					said = true
				}
				wait(o.ctx, watchAgain)
				wake()
			}
		})
	}
	keep("kernel", func(ctx context.Context) error {
		s, err := listenKernel(unix.NETLINK_ROUTE, groupsRoute)
		if err != nil {
			return err
		}
		defer closeWith(ctx, s)()
		return follow(s, func(m []nlMessage) {
			if !concernsOnly(m, int(o.own.Load())) {
				wake()
			}
		})
	})
	keep("packet filter", func(ctx context.Context) error {
		s, err := listenKernel(unix.NETLINK_NETFILTER, groupsFilter)
		if err != nil {
			return err
		}
		defer closeWith(ctx, s)()
		return follow(s, func(m []nlMessage) {
			for _, one := range m {
				if one.kind == unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_DELTABLE {
					o.unfiltered.Store(true)
					wake()
				}
			}
		})
	})
	keep("bus", func(ctx context.Context) error {
		return o.bus.signals(ctx, wake, func() { o.events.Emit(platform.EventWake) })
	})
	// systemd-resolved sends no signal when another program gives a link domains, and nobody
	// else may watch its folder. A VPN that asks for every name would get those of the user
	// until the next look. The time of the folder changes with every file in it.
	keep("settings of links", func(ctx context.Context) error {
		before := o.linksChanged()
		for wait(ctx, lookLinks) {
			if !o.onLink() {
				continue
			}
			if now := o.linksChanged(); !slices.Equal(now, before) {
				before = now
				wait(ctx, lookPause) // systemd-resolved reads the files of systemd-networkd itself
				wake()
			}
		}
		return ctx.Err()
	})
	files := newFileWatch(wake)
	if files != nil {
		o.work.Go(files.run)
		defer files.close()
	}

	policy := o.policySum()
	for {
		if files != nil {
			files.follow(o.followed())
		}
		o.compare()
		if sum := o.policySum(); sum != policy {
			policy = sum
			o.events.Emit(platform.EventPolicy)
		}
		if !wait(o.ctx, lookPause) {
			return
		}
		next := lookEvery
		if o.waits() {
			next = lookSoon
		}
		tick := time.NewTimer(next)
		select {
		case <-changed:
		case <-tick.C:
		case <-o.ctx.Done():
			tick.Stop()
			return
		}
		tick.Stop()
	}
}

// linksChanged returns when the settings of links were written last.
func (o *OS) linksChanged() []time.Time {
	at := make([]time.Time, len(o.paths.links))
	for i, path := range o.paths.links {
		if info, err := os.Stat(path); err == nil {
			at[i] = info.ModTime()
		}
	}
	return at
}

// onLink reports whether names reach the agent through systemd-resolved, so that the
// settings of other links matter.
func (o *OS) onLink() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.steering.tunnel != nil
}

func (o *OS) waits() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.steering.missing.IsZero()
}

// wait returns false when ctx ended first.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// closeWith closes a socket when ctx ends, which ends its reader, or when the function
// that it returns is called.
func closeWith(ctx context.Context, s *os.File) func() {
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	return func() {
		if stop() {
			_ = s.Close()
		}
	}
}

// compare repairs the steering, and reports what somebody else changed and another
// network.
func (o *OS) compare() {
	ctx, cancel := context.WithTimeout(o.ctx, lookLimit)
	defer cancel()
	o.mu.Lock()
	if o.steering.target != nil {
		foreign, err := o.apply(ctx, o.unfiltered.Swap(false))
		if err != nil && ctx.Err() == nil {
			o.log.Debug("the DNS settings of the system could not be repaired", "error", err)
		}
		if foreign {
			o.events.Emit(platform.EventSteering)
		}
	}
	o.mu.Unlock()

	s, err := o.look(ctx)
	if err != nil {
		return // the engine asks by itself when it could not read the network
	}
	n := o.network(s)
	o.lastLock.Lock()
	same := o.last != nil && reflect.DeepEqual(*o.last, n)
	o.last = &n
	o.lastLock.Unlock()
	if !same {
		o.events.Emit(platform.EventNetwork)
	}
}

// policySum changes when the managed policy does, its owner and rights included.
func (o *OS) policySum() [sha256.Size]byte {
	info, err := os.Lstat(o.paths.managed)
	if err != nil {
		return [sha256.Size]byte{}
	}
	b, _ := readFile(o.paths.managed)
	h := sha256.New()
	h.Write(b)
	h.Write([]byte(info.Mode().String()))
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		_ = binary.Write(h, binary.NativeEndian, s.Uid)
	}
	return [sha256.Size]byte(h.Sum(nil))
}

// followed are the files whose change matters now.
func (o *OS) followed() []string {
	out := append([]string{o.paths.resolv, o.paths.managed}, o.paths.watched...)
	if before, ok := o.originalResolv(); ok && before.Link != "" {
		out = append(out, before.behind(o.paths.resolv))
	}
	return out
}

// fileWatch reports changes of files, also when they are replaced or appear.
type fileWatch struct {
	file  *os.File
	fd    int
	wake  func()
	names chan map[string]bool // one element: the base names that matter
}

func newFileWatch(wake func()) *fileWatch {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil // the look every 30 seconds finds it
	}
	w := &fileWatch{file: os.NewFile(uintptr(fd), "inotify"), fd: fd, wake: wake, names: make(chan map[string]bool, 1)} //nolint:gosec // G115: a file descriptor
	w.names <- map[string]bool{}
	return w
}

func (w *fileWatch) close() { _ = w.file.Close() }

// follow watches the folders of the files, and the files themselves, because something may
// be mounted over one. A folder that does not exist yet is watched for in the one above.
// Asking again for the same folder changes nothing.
func (w *fileWatch) follow(files []string) {
	names := map[string]bool{}
	for _, path := range files {
		names[filepath.Base(path)] = true
		dir := filepath.Dir(path)
		if _, err := os.Stat(dir); err != nil {
			names[filepath.Base(dir)] = true
			dir = filepath.Dir(dir)
		}
		_, _ = unix.InotifyAddWatch(w.fd, dir, unix.IN_CREATE|unix.IN_MOVED_TO|unix.IN_MOVED_FROM|unix.IN_DELETE|unix.IN_CLOSE_WRITE|unix.IN_ATTRIB|unix.IN_ONLYDIR)
		_, _ = unix.InotifyAddWatch(w.fd, path, unix.IN_CLOSE_WRITE|unix.IN_MODIFY)
	}
	<-w.names
	w.names <- names
}

func (w *fileWatch) run() {
	buf := make([]byte, 16<<10)
	for {
		n, err := w.file.Read(buf)
		if err != nil {
			return
		}
		names := <-w.names
		w.names <- names
		for b := buf[:n]; len(b) >= unix.SizeofInotifyEvent; {
			length := int(binary.NativeEndian.Uint32(b[unsafe.Offsetof(unix.InotifyEvent{}.Len):]))
			end := unix.SizeofInotifyEvent + length
			if end > len(b) {
				break
			}
			name := strings.TrimRight(string(b[unix.SizeofInotifyEvent:end]), "\x00")
			if name == "" || names[name] { // no name: the file itself
				w.wake()
			}
			b = b[end:]
		}
	}
}
