// Command kudurru-agent-tray is the status icon of the Kudurru Agent for Linux and
// Windows (dev-docs/device-agent.md 11.3 and 11.8). It runs with the rights of the user
// and talks only to the status endpoint of the service. macOS has no icon in the first
// release; the program builds there and says so.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/robertherbaugh/kudurru/internal/version"
)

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
		return show(ctx, dialStatus)
	case len(args) == 1 && args[0] == "version":
		info := version.Get()
		_, err := fmt.Fprintf(out, "kudurru-agent-tray %s (%s, %s, %s)\n", info.Version, info.Commit, info.Date, info.Platform)
		return err
	default:
		_, err := fmt.Fprintf(out, "Usage: kudurru-agent-tray [version]\n\nShows whether this computer is protected. It takes no other arguments.\n")
		return err
	}
}
