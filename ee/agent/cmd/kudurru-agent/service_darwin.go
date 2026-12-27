package main

import (
	"context"
	"os"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/osdarwin"
)

// systemService is launchd (dev-docs/device-agent.md 14.1).
type systemService struct{}

// host runs in the foreground, as launchd wants it. launchd starts the program again
// after it has ended, but has no eye on one that only stopped answering.
func (systemService) host(ctx context.Context, serve func(context.Context, func(func(context.Context) error)) error) error {
	return foreground(ctx, func(ctx context.Context, _ func(func(context.Context) error)) error {
		return serve(ctx, func(healthy func(context.Context) error) {
			go func() {
				if desktop.Watch(ctx, healthy) != nil {
					os.Exit(1)
				}
			}()
		})
	})
}

func (systemService) allowed(cli.InstallOptions) error { return nil }

func (systemService) register(ctx context.Context, program string, _ cli.InstallOptions) error {
	return osdarwin.Register(ctx, program)
}

func (systemService) stop(ctx context.Context) error { return osdarwin.Stop(ctx) }

func (systemService) unregister(ctx context.Context) error { return osdarwin.Unregister(ctx) }
