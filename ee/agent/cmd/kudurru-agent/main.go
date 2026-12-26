// Command kudurru-agent is the Kudurru Agent: the service and its command line
// (dev-docs/device-agent.md 11.8). The commands are in package cli; this package connects
// them and the engine with the operating system.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Main(ctx, environment(), os.Args[1:])
	stop()
	os.Exit(code)
}

func environment() *cli.Env {
	info, err := os.Stdin.Stat()
	env := &cli.Env{
		GOOS: runtime.GOOS, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Typed:    err == nil && info.Mode()&os.ModeCharDevice != 0,
		Terminal: terminal, Dial: ipc.Dial, Admin: isAdmin, Homes: homes(),
		System: &machine{
			newOS: newOS, dir: store.Dir, managed: store.ReadManaged, listen: ipc.Listen, dial: ipc.Dial, user: ipc.User, log: serviceLog, service: systemService{},
			stderr: os.Stderr,
		},
	}
	setDesktop(env)
	return env
}

// serviceLog is where the log of the service goes: to standard error on Linux, which
// systemd keeps, else to a file in the state folder.
func serviceLog(s *store.Store) (io.Writer, func(), error) {
	if runtime.GOOS == "linux" {
		return os.Stderr, func() {}, nil
	}
	f, err := s.LogFile()
	if err != nil {
		return nil, nil, err
	}
	return f, func() { _ = f.Close() }, nil
}
