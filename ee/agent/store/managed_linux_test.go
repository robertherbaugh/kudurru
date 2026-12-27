package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadManagedFile(t *testing.T) {
	path, me := filepath.Join(t.TempDir(), "managed.json"), uint32(os.Getuid()) //nolint:gosec // G115: a user ID
	if m, p, err := readManagedFile(path, me); m != (Managed{}) || p != NoProblem || err != nil {
		t.Fatalf("no policy: %+v, %q, %v", m, p, err)
	}
	must(t, os.WriteFile(path, []byte(`{"HideTray":true}`), 0o600))
	if m, p, err := readManagedFile(path, me); !m.HideTray || p != NoProblem || err != nil {
		t.Fatalf("policy: %+v, %q, %v", m, p, err)
	}
	if m, p, err := readManagedFile(path, me+1); m != (Managed{}) || p != Untrusted || err == nil {
		t.Fatalf("policy of somebody else: %+v, %q, %v", m, p, err)
	}
	must(t, os.WriteFile(path, []byte(`{"HideTry":true}`), 0o600))
	if m, p, err := readManagedFile(path, me); m != (Managed{}) || p != Invalid || err == nil {
		t.Fatalf("misspelled: %+v, %q, %v", m, p, err)
	}
}
