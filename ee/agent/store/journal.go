package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// Journal implements platform.Journal in one file. Each change of it is on the disk
// before the call returns, so that the change of the system that follows can be undone
// after a power cut.
type Journal struct {
	store  *Store
	loaded bool // without an error; else the next call reads again
	list   []platform.JournalEntry
	err    error
}

type journalContent struct {
	Version int                     `json:"version"`
	Entries []platform.JournalEntry `json:"entries"`
}

func (j *Journal) load() {
	if j.loaded {
		return
	}
	var c journalContent
	if _, j.err = j.store.readJSON(journalFile, false, &c); j.err == nil {
		j.list, j.loaded = c.Entries, true
	}
}

// Err is the error of reading the file; Entries are empty then. A journal that cannot be
// read is never written over: the next try may read it. SetAside is for one that is damaged.
func (j *Journal) Err() error {
	j.store.mu.Lock()
	defer j.store.mu.Unlock()
	j.load()
	return j.err
}

// SetAside renames a journal that is damaged, so that the agent can begin an empty one. The
// adapter then finds the agent's changes by their names. It reports whether there was one to
// set aside. A journal that only cannot be read now stays: the next try may read it.
func (j *Journal) SetAside() (bool, error) {
	j.store.mu.Lock()
	defer j.store.mu.Unlock()
	j.load()
	if !errors.Is(j.err, errDamaged) {
		return false, nil
	}
	if err := os.Rename(filepath.Join(j.store.dir, journalFile), filepath.Join(j.store.dir, journalOld)); err != nil {
		return false, err
	}
	j.store.syncDir()
	j.list, j.err, j.loaded = nil, nil, true
	return true, nil
}

// Entries implements platform.Journal.
func (j *Journal) Entries() []platform.JournalEntry {
	j.store.mu.Lock()
	defer j.store.mu.Unlock()
	j.load()
	return slices.Clone(j.list)
}

// Add implements platform.Journal.
func (j *Journal) Add(e platform.JournalEntry) error {
	j.store.mu.Lock()
	defer j.store.mu.Unlock()
	j.load()
	if j.err != nil {
		return j.err
	}
	next := append(slices.Clone(j.list), e)
	if err := j.save(next); err != nil {
		return err
	}
	j.list = next
	return nil
}

// Remove implements platform.Journal. A disk that is full or read-only does not stop it, or
// the changes before this one would stay: a file that still has the entry does no harm,
// because an undo changes nothing that does not hold the agent's value any more. The next
// change of the journal writes the whole list again, and an empty list needs no file.
func (j *Journal) Remove() error {
	j.store.mu.Lock()
	defer j.store.mu.Unlock()
	j.load()
	if j.err != nil {
		return j.err
	}
	if len(j.list) == 0 {
		return errors.New("the journal is empty")
	}
	j.list = slices.Clone(j.list[:len(j.list)-1])
	if len(j.list) > 0 {
		_ = j.save(j.list)
		return nil
	}
	return j.store.remove(journalFile)
}

func (j *Journal) save(list []platform.JournalEntry) error {
	return j.store.writeJSON(journalFile, false, journalContent{Version: 1, Entries: list})
}
