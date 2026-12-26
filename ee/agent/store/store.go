// Package store keeps the files of the agent (dev-docs/device-agent.md 11.8): the
// credential, the settings of the server, the journal of changes to the system and the
// agent's own memory. It also reads the managed policy.
//
// Every file is written to a temporary file, synced and renamed, so that a power cut
// leaves the old or the new content. Secrets pass through the operating system's Seal
// before they reach the disk. Only files with a fixed name in one folder exist: no path
// comes from a caller, and a link in the place of a file is refused (11.10, rules 2 and
// 3).
package store

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The files.
const (
	secretFile  = "secret.bin"
	pendingFile = "pending.bin"
	configFile  = "config.json"
	prevFile    = "config.prev.json"
	// The copies of the two files whose loss would open a closed group. They are written
	// after the file itself, so one of the two is always whole, and removed before it.
	secretCopy  = "secret.good.bin"
	configCopy  = "config.good.json"
	stateFile   = "state.json"
	journalFile = "journal.json"
	journalOld  = "journal.damaged.json" // for a person who looks for the reason
)

const maxFile = 4 << 20

// Sealer protects a secret at rest; platform.OS is one.
type Sealer interface {
	Seal(plain []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// Store is the state folder. Its methods are safe for concurrent use.
type Store struct {
	dir     string
	mu      sync.Mutex
	sealer  Sealer
	journal *Journal
}

// New returns the store of a folder and touches nothing. The folder has to exist before
// the first write: platform.OS.PrepareState makes it with the right owner and rights.
func New(dir string) *Store {
	s := &Store{dir: dir}
	s.journal = &Journal{store: s}
	return s
}

// Dir returns the folder.
func (s *Store) Dir() string { return s.dir }

// SetSealer names who protects the secrets. Without one the files with secrets can
// neither be read nor written.
func (s *Store) SetSealer(v Sealer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sealer = v
}

// Journal returns the durable list of what has to be undone on the system.
func (s *Store) Journal() *Journal { return s.journal }

// read returns the content of a file, and nil when there is none.
func (s *Store) read(name string) ([]byte, error) {
	path := filepath.Join(s.dir, name)
	before, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path) //nolint:gosec // G304: a fixed name in the state folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		return nil, errors.Join(fmt.Errorf("%s was exchanged while it was opened", path), err)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(b) > maxFile {
		err = fmt.Errorf("%s is too large", path)
	}
	return b, err
}

// write replaces a file as a whole.
func (s *Store) write(name string, content []byte) error {
	f, err := os.CreateTemp(s.dir, name+".*.tmp") // mode 0600, a new file, never through a link
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, filepath.Join(s.dir, name))
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	s.syncDir()
	return nil
}

func (s *Store) remove(names ...string) error {
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	s.syncDir()
	return errors.Join(errs...)
}

// syncDir makes a rename or a removal last. Windows cannot sync a folder and does not
// need to.
func (s *Store) syncDir() {
	if d, err := os.Open(s.dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Clean removes temporary files that an interrupted write left behind.
func (s *Store) Clean() {
	left, _ := filepath.Glob(filepath.Join(s.dir, "*.tmp"))
	for _, path := range left {
		_ = os.Remove(path)
	}
}

// Wipe removes every file of the agent except a journal that is not empty or cannot be
// read: somebody may still need it to restore the system.
func (s *Store) Wipe() error {
	s.Clean()
	names := []string{secretCopy, configCopy, secretFile, pendingFile, configFile, prevFile, stateFile, journalOld}
	if len(s.journal.Entries()) == 0 && s.journal.Err() == nil {
		names = append(names, journalFile)
	}
	logs := &LogFile{dir: filepath.Join(s.dir, logDir)}
	if info, err := os.Lstat(logs.dir); err == nil && info.IsDir() {
		for n := range logFiles {
			names = append(names, filepath.Join(logDir, filepath.Base(logs.path(n))))
		}
	}
	err := s.remove(names...)
	_ = os.Remove(logs.dir) // stays when somebody else put something there
	return err
}

// errDamaged is in the error about a file that was read and holds no JSON of the agent.
// Reading it once more does not help, unlike after an error of the disk.
var errDamaged = errors.New("is damaged")

func (s *Store) readJSON(name string, sealed bool, v any) (found bool, err error) {
	b, err := s.read(name)
	if b == nil || err != nil {
		return false, err
	}
	if sealed {
		if b, err = s.unseal(b); err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := json.Unmarshal(b, v); err != nil {
		if sealed {
			return false, fmt.Errorf("%s %w", name, errDamaged) // the error could quote a secret
		}
		return false, fmt.Errorf("%s %w: %w", name, errDamaged, err)
	}
	return true, nil
}

func (s *Store) writeJSON(name string, sealed bool, v any) error {
	b, err := json.Marshal(v, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	if sealed {
		if b, err = s.sealWith(b); err != nil {
			return err
		}
	}
	return s.write(name, b)
}

var errNoSealer = errors.New("the protection for secrets is missing")

func (s *Store) sealWith(b []byte) ([]byte, error) {
	s.mu.Lock()
	v := s.sealer
	s.mu.Unlock()
	if v == nil {
		return nil, errNoSealer
	}
	return v.Seal(b)
}

func (s *Store) unseal(b []byte) ([]byte, error) {
	s.mu.Lock()
	v := s.sealer
	s.mu.Unlock()
	if v == nil {
		return nil, errNoSealer
	}
	return v.Open(b)
}

// Identity returns the enrollment, or nil when this machine has none. An error beside an
// enrollment says that one of its two files was damaged or missing and the other one
// helped; the caller writes both again with SetIdentity.
func (s *Store) Identity() (*Identity, error) {
	read := func(name string) (*Identity, error) {
		v := new(Identity)
		if found, err := s.readJSON(name, true, v); !found {
			return nil, err
		}
		return v, nil
	}
	return either(secretFile, secretCopy, read)
}

// SetIdentity stores the enrollment; nil removes it with the settings that came with it.
func (s *Store) SetIdentity(v *Identity) error {
	if v == nil {
		return s.remove(secretCopy, configCopy, secretFile, configFile, prevFile)
	}
	if err := s.writeJSON(secretFile, true, v); err != nil {
		return err
	}
	return s.writeJSON(secretCopy, true, v)
}

// either reads a file and its copy and returns the first one that is whole. read returns
// nil for a file that is missing or damaged. err is nil only when both files are whole or
// both are missing.
func either[T any](name, copied string, read func(name string) (*T, error)) (*T, error) {
	v, err := read(name)
	second, copyErr := read(copied)
	switch {
	case v == nil && second == nil:
		return nil, errors.Join(err, copyErr)
	case v == nil:
		return second, errors.Join(fmt.Errorf("%s was damaged or missing; its copy is used", name), err)
	case second == nil:
		return v, errors.Join(fmt.Errorf("%s was damaged or missing", copied), copyErr)
	}
	return v, nil
}

// Pending returns the enrollment that has not ended yet, or nil.
func (s *Store) Pending() (*Pending, error) {
	v := new(Pending)
	if found, err := s.readJSON(pendingFile, true, v); !found {
		return nil, err
	}
	return v, nil
}

// SetPending stores it; nil removes it.
func (s *Store) SetPending(v *Pending) error {
	if v == nil {
		return s.remove(pendingFile)
	}
	return s.writeJSON(pendingFile, true, v)
}

// Config returns the settings of the server and the ones before them, which are still
// in the race until the new endpoints have worked once. A file that is damaged or holds
// what this agent does not understand counts as absent. An error beside current says
// that one of its two files was damaged or missing and the other one helped; the caller
// writes both again with SetConfig.
func (s *Store) Config() (current, previous *deviceproto.Config, err error) {
	read := func(name string) (*deviceproto.Config, error) {
		b, err := s.read(name)
		if b == nil || err != nil {
			return nil, err
		}
		c := new(deviceproto.Config)
		if err := deviceproto.DecodeStrict(b, c); err != nil {
			return nil, fmt.Errorf("%s is damaged: %w", name, err)
		}
		return c, nil
	}
	current, err = either(configFile, configCopy, read)
	previous, _ = read(prevFile) // without it only the new endpoints are left to try
	return current, previous, err
}

// SetConfig stores both; nil removes one. The previous settings are written first, so
// that a power cut never leaves only endpoints that have not worked yet.
func (s *Store) SetConfig(current, previous *deviceproto.Config) error {
	for _, f := range []struct {
		name   string
		config *deviceproto.Config
	}{{prevFile, previous}, {configFile, current}, {configCopy, current}} {
		if f.config == nil {
			if err := s.remove(f.name); err != nil {
				return err
			}
			continue
		}
		b, err := deviceproto.Encode(f.config)
		if err != nil {
			return err
		}
		if err := s.write(f.name, b); err != nil {
			return err
		}
	}
	return nil
}

// State returns the agent's memory. A damaged file starts empty; err says so, and found
// is false for a missing and for a damaged one.
func (s *Store) State() (v *State, found bool, err error) {
	v = new(State)
	if found, err = s.readJSON(stateFile, false, v); !found {
		v = new(State)
	}
	v.fill()
	return v, found, err
}

// SetState stores it.
func (s *Store) SetState(v *State) error {
	v.Version = 1
	return s.writeJSON(stateFile, false, v)
}
