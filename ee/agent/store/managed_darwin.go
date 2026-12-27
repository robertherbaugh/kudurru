package store

import (
	"context"
	"os/exec"
	"time"
)

const (
	// DefaultDir is the state folder of the system (11.8). The adapter makes it.
	DefaultDir = "/Library/Application Support/Kudurru Agent"
	// managedFile is where macOS keeps the preferences that a management profile sets
	// for the whole machine.
	managedFile = "/Library/Managed Preferences/io.kudurru.agent.plist"
)

// Dir returns the state folder of the system.
func Dir() (string, error) { return DefaultDir, nil }

// ReadManaged reads the policy. The zero value stands for "none"; with an error or the
// problems Untrusted and Invalid nothing of the policy is used.
func ReadManaged() (Managed, Problem, error) {
	b, problem, err := readOwned(managedFile, 0)
	if b == nil || err != nil {
		return Managed{}, problem, err
	}
	// The file is a binary property list. plutil is part of the system, gets a fixed
	// argument list and an empty environment (11.10, rule 4), and writes only to its
	// standard output.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", managedFile)
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return Managed{}, Invalid, errManaged
	}
	m, err := ParseManaged(out)
	if err != nil {
		return Managed{}, Invalid, err
	}
	return m, problem, nil
}
