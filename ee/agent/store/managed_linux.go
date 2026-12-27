package store

const (
	// DefaultDir is the state folder of the system (11.8). The adapter makes it.
	DefaultDir  = "/var/lib/kudurru-agent"
	managedFile = "/etc/kudurru-agent/managed.json"
)

// Dir returns the state folder of the system.
func Dir() (string, error) { return DefaultDir, nil }

// ReadManaged reads the policy. The zero value stands for "none"; with an error or the
// problems Untrusted and Invalid nothing of the policy is used.
func ReadManaged() (Managed, Problem, error) { return readManagedFile(managedFile, 0) }

func readManagedFile(path string, owner uint32) (Managed, Problem, error) {
	b, problem, err := readOwned(path, owner)
	if b == nil || err != nil {
		return Managed{}, problem, err
	}
	m, err := ParseManaged(b)
	if err != nil {
		return Managed{}, Invalid, err
	}
	return m, problem, nil
}
