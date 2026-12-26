//go:build unix

package main

import (
	"io"
	"os"
	"os/user"
	"slices"
)

// terminal opens the terminal of the person, also when the standard input is a pipe.
func terminal() (io.ReadWriteCloser, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }

func isAdmin() bool { return os.Geteuid() == 0 }

// homes are those of the user and, under sudo, of the user who called it.
func homes() []string {
	var out []string
	if h, err := os.UserHomeDir(); err == nil {
		out = append(out, h)
	}
	if name := os.Getenv("SUDO_USER"); name != "" && isAdmin() {
		if u, err := user.Lookup(name); err == nil && !slices.Contains(out, u.HomeDir) {
			out = append(out, u.HomeDir)
		}
	}
	return out
}
