// Command kudurru-agent-tray is what a person sees of the Kudurru Agent
// (dev-docs/device-agent.md 11.3 and 11.8): an icon with a menu, and on Windows and macOS
// also a window. It runs with the rights of the user and talks only to the status endpoint
// of the service.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/robertherbaugh/kudurru/internal/version"
)

const usage = `Usage: kudurru-agent-tray [icon | version]

Shows whether this computer is protected. With "icon" it opens no window, which is how the
desktop starts it. It takes no other arguments.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	switch {
	case len(args) == 0:
		return show(ctx, dialStatus, true)
	case len(args) == 1 && args[0] == "icon":
		return show(ctx, dialStatus, false)
	case len(args) == 1 && args[0] == "version":
		info := version.Get()
		_, err := fmt.Fprintf(out, "kudurru-agent-tray %s (%s, %s, %s)\n", info.Version, info.Commit, info.Date, info.Platform)
		return err
	default:
		_, err := fmt.Fprint(out, usage)
		return err
	}
}
