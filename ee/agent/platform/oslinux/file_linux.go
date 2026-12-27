package oslinux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// paths are the files that the adapter uses; tests put them somewhere else.
type paths struct {
	resolv  string   // the file that programs read
	stub    string   // the one of systemd-resolved, whose programs reach the agent's link
	managed string   // the managed policy
	state   string   // the state folder
	watched []string // further files whose change can mean another network
	links   []string // folders with a file for the DNS settings of each link

	put func(path string, o original) error // writes one of them
}

func systemPaths(state string) paths {
	return paths{
		resolv: "/etc/resolv.conf", stub: "/run/systemd/resolve/stub-resolv.conf", managed: "/etc/kudurru-agent/managed.json", state: state,
		watched: []string{"/run/systemd/resolve/resolv.conf", "/run/NetworkManager/resolv.conf", "/run/resolvconf/resolv.conf"},
		links:   []string{"/run/systemd/resolve/netif", "/run/systemd/netif/links"},
		put:     put,
	}
}

// Files in the state folder for restore-dns.sh, which works without this program. The
// first one is a copy of what /etc/resolv.conf was: a file, or a link as it was; the
// second one says that there was none. The third one tells the script to change nothing,
// because the group is closed.
const (
	savedFile  = "resolv.conf.saved"
	absentFile = "resolv.conf.absent"
	stickyFile = "sticky"
)

// original is what /etc/resolv.conf was: a link, a file, or nothing. It is the undo of
// the journal entry "resolvconf".
type original struct {
	Link    string `json:"link,omitzero"`
	Content []byte `json:"content,omitzero"`
	Mode    uint32 `json:"mode,omitzero"`
	Absent  bool   `json:"absent,omitzero"`
}

// readOriginal returns what is at the path now, and the content that programs see there.
func readOriginal(path string) (o original, content []byte, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return original{Absent: true}, nil, nil
	}
	if err != nil {
		return o, nil, err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if o.Link, err = os.Readlink(path); err != nil {
			return o, nil, err
		}
		content, err = readFile(path)
		if err != nil { // a link to nowhere is a value, too
			content = nil
		}
		return o, content, nil
	case info.Mode().IsRegular():
		if content, err = readFile(path); err != nil {
			return o, nil, err
		}
		o.Content, o.Mode = content, uint32(info.Mode().Perm())
		return o, content, nil
	default:
		return o, nil, fmt.Errorf("%s is neither a file nor a link", path)
	}
}

// The agent also writes the original as a comment into its own /etc/resolv.conf: for the
// person who repairs a machine by hand, and for the agent when its state folder is lost.
const (
	noteLink   = "# Before, this was a link to "
	noteFile   = "# Before, this file said:\n"
	noteLine   = "#| "
	noteLength = 200 // of a line; old C libraries read a very long one in parts
)

// note is the original as a comment, or nothing when it is not plain text.
func note(o original) string {
	plain := func(s string) bool {
		return len(s) <= noteLength && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f })
	}
	if o.Link != "" && plain(o.Link) {
		return noteLink + o.Link + "\n"
	}
	if len(o.Content) == 0 || len(o.Content) > maxResolv/2 {
		return ""
	}
	var b strings.Builder
	b.WriteString(noteFile)
	for line := range strings.Lines(string(o.Content)) {
		line = strings.TrimSuffix(line, "\n")
		if !plain(line) {
			return ""
		}
		b.WriteString(noteLine + line + "\n")
	}
	if b.Len() > maxResolv/2 {
		return ""
	}
	return b.String()
}

// noted reads the comment of note in a file of the agent.
func noted(content []byte) (o original, ok bool) {
	inside := false
	for line := range strings.Lines(string(content)) {
		if to, found := strings.CutPrefix(line, noteLink); found && !inside {
			to = strings.TrimSuffix(to, "\n")
			return original{Link: to}, to != ""
		}
		if text, found := strings.CutPrefix(line, noteLine); found && inside {
			o.Content, ok = append(o.Content, text...), true
		}
		inside = inside || line == noteFile
	}
	o.Mode = 0o644
	return o, ok && !ours(o.Content)
}

// readFile reads a small file of the system. It never waits for the other end of a pipe.
func readFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0) //nolint:gosec // G304: a fixed path, or where a link of root leads
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(fmt.Errorf("%s is not a regular file", path), err)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxResolv+1))
	if err == nil && len(b) > maxResolv {
		err = fmt.Errorf("%s is too large", path)
	}
	return b, err
}

// temporary is in the name of a file that put has not put in its place yet.
const temporary = ".kudurru-"

// put makes path what o says. A file is replaced as a whole. It is written in place where
// that is not possible: something is mounted there, or the disk is full, and the original
// needs no more room than what is there now.
func put(path string, o original) error {
	switch {
	case o.Absent:
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	case o.Link != "":
		tmp := fmt.Sprintf("%s%s%d", path, temporary, time.Now().UnixNano())
		err := os.Symlink(o.Link, tmp)
		if err == nil {
			if err = os.Rename(tmp, path); err != nil {
				err = errors.Join(err, os.Remove(tmp))
			}
		} else if errors.Is(err, unix.ENOSPC) {
			_ = os.Remove(path) // there is room for one of them
			err = os.Symlink(o.Link, path)
		}
		if err != nil {
			return err
		}
	default:
		if err := putFile(path, o); err != nil {
			return err
		}
	}
	// The journal forgets the change next, and may be on another disk. A folder that cannot be
	// synced changes nothing about what every program reads now.
	if d, err := os.Open(filepath.Dir(path)); err == nil { //nolint:gosec // G304: the folder of a fixed path
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func putFile(path string, o original) error {
	mode := fs.FileMode(o.Mode).Perm()
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+temporary+"*")
	if err != nil {
		if errors.Is(err, unix.EROFS) || errors.Is(err, unix.EACCES) || noRoom(err, path, o) {
			return inPlace(path, o.Content, err) // only this one file can be written
		}
		return err
	}
	_, err = tmp.Write(o.Content)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err == nil {
		return nil
	}
	err = errors.Join(err, os.Remove(tmp.Name()))
	if errors.Is(err, unix.EBUSY) {
		return inPlace(path, o.Content, err)
	}
	if noRoom(err, path, o) {
		return errors.Join(inPlace(path, o.Content, err), os.Chmod(path, mode))
	}
	return err
}

// noRoom reports whether the disk is full and the file at path has room for the content.
func noRoom(err error, path string, o original) bool {
	if !errors.Is(err, unix.ENOSPC) && !errors.Is(err, unix.EDQUOT) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() >= int64(len(o.Content))
}

func inPlace(path string, content []byte, why error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NOFOLLOW, 0) //nolint:gosec // G304: a fixed path
	if err != nil {
		return errors.Join(why, err)
	}
	// Longer first and cut off afterwards, so that a program never reads an empty file.
	_, err = f.WriteAt(content, 0)
	if err == nil {
		err = f.Truncate(int64(len(content)))
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// sweep removes the temporary files that a kill in the middle of put left behind.
func (p paths) sweep() {
	for _, name := range []string{p.resolv, filepath.Join(p.state, savedFile), filepath.Join(p.state, absentFile), filepath.Join(p.state, stickyFile)} {
		left, _ := filepath.Glob(name + temporary + "*")
		for _, path := range left {
			_ = os.Remove(path)
		}
	}
}

// save leaves the original for restore-dns.sh.
func (p paths) save(o original) error {
	saved, absent := filepath.Join(p.state, savedFile), filepath.Join(p.state, absentFile)
	if o.Absent {
		if err := p.put(absent, original{Mode: 0o600}); err != nil {
			return err
		}
		return p.put(saved, original{Absent: true})
	}
	if err := p.put(saved, o); err != nil {
		return err
	}
	return p.put(absent, original{Absent: true})
}

// forget removes what is left for restore-dns.sh.
func (p paths) forget() error {
	p.sweep()
	var errs []error
	for _, name := range []string{savedFile, absentFile, stickyFile} {
		errs = append(errs, p.put(filepath.Join(p.state, name), original{Absent: true}))
	}
	return errors.Join(errs...)
}

// setSticky tells restore-dns.sh whether the group is closed.
func (p paths) setSticky(on bool) error {
	path := filepath.Join(p.state, stickyFile)
	_, err := os.Lstat(path)
	switch {
	case on && errors.Is(err, fs.ErrNotExist):
		return p.put(path, original{Mode: 0o600})
	case !on && err == nil:
		return p.put(path, original{Absent: true})
	}
	return nil
}

// isResolved reports whether programs that read /etc/resolv.conf ask systemd-resolved:
// the file is its stub file, or a copy of it that names its address.
func (p paths) isResolved(o original, content []byte) bool {
	if o.Link != "" {
		to := o.Link
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(p.resolv), to)
		}
		if stub, err := filepath.EvalSymlinks(p.stub); filepath.Clean(to) == p.stub || err == nil && filepath.Clean(to) == stub {
			return true
		}
	}
	f := parseResolv(content, netip.AddrPort{})
	for _, s := range f.servers {
		if a := s.Addr(); a != resolvedStub && a != resolvedProxy {
			return false
		}
	}
	return len(f.servers) > 0
}

// The addresses on which systemd-resolved answers programs.
var (
	resolvedStub  = netip.MustParseAddr("127.0.0.53")
	resolvedProxy = netip.MustParseAddr("127.0.0.54")
)

const (
	restoreconPath = "/usr/sbin/restorecon"
	nftPath        = "/usr/sbin/nft"
	programTime    = 10 * time.Second
)

// relabel gives a new /etc/resolv.conf the label that SELinux wants for it. Without one,
// confined programs could not read the file.
func relabel(ctx context.Context, path string) error {
	if _, err := os.Stat("/sys/fs/selinux/enforce"); err != nil {
		return nil //nolint:nilerr // no SELinux
	}
	if _, err := os.Stat(restoreconPath); err != nil {
		return nil //nolint:nilerr // and nobody who knows its labels
	}
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	c := exec.CommandContext(ctx, restoreconPath, path) //nolint:gosec // G204: a fixed program and a path of the agent
	c.Env = []string{}
	return c.Run()
}

// filter is the packet filter of the system.
type filter interface {
	// has reports whether the table of strict mode is there.
	has(ctx context.Context) (bool, error)
	// run gives fixed text to nft.
	run(ctx context.Context, rules string) error
}

type nft struct{}

var errNoFilter = errors.New("the program nft is missing")

func (nft) has(ctx context.Context) (bool, error) {
	if _, err := os.Stat(nftPath); err != nil {
		return false, errNoFilter
	}
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	c := exec.CommandContext(ctx, nftPath, "list", "chain", "inet", "kudurru_agent", "output")
	c.Env = []string{}
	err := c.Run()
	if e := (*exec.ExitError)(nil); errors.As(err, &e) && ctx.Err() == nil {
		return false, nil
	}
	return err == nil, err
}

func (nft) run(ctx context.Context, rules string) error {
	if _, err := os.Stat(nftPath); err != nil {
		return errNoFilter
	}
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	c := exec.CommandContext(ctx, nftPath, "-f", "-")
	c.Env, c.Stdin = []string{}, strings.NewReader(rules)
	var out bytes.Buffer
	c.Stderr = &out
	if err := c.Run(); err != nil {
		first, _, _ := strings.Cut(out.String(), "\n")
		return fmt.Errorf("nft: %w: %.200q", err, first)
	}
	return nil
}
