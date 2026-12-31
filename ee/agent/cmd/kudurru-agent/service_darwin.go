package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/osdarwin"
	"github.com/robertherbaugh/kudurru/internal/version"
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

// register also installs the icon. The computer is protected without it, so an icon that
// does not start is no failure of the installation.
func (systemService) register(ctx context.Context, program string, _ cli.InstallOptions) error {
	if err := osdarwin.Register(ctx, program); err != nil {
		return err
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err == nil {
		err = osdarwin.RegisterIcon(ctx, self, version.Get().Version)
	}
	if err != nil {
		slog.New(slog.NewTextHandler(os.Stderr, nil)).Warn("the service works, but its icon is not in the menu bar", "error", err)
	}
	return nil
}

func (systemService) stop(ctx context.Context) error { return osdarwin.Stop(ctx) }

func (systemService) unregister(ctx context.Context) error { return osdarwin.Unregister(ctx) }
