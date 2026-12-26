package main

import (
	"context"
	"fmt"
	"os"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/oslinux"
)

// systemService is systemd (dev-docs/device-agent.md 13).
type systemService struct{}

func (systemService) host(ctx context.Context, serve func(context.Context, func(func(context.Context) error)) error) error {
	return oslinux.Host(ctx, serve)
}

func (systemService) allowed(cli.InstallOptions) error { return nil }

func (systemService) register(ctx context.Context, program string, _ cli.InstallOptions) error {
	return oslinux.Register(ctx, program)
}

func (systemService) stop(ctx context.Context) error { return oslinux.Stop(ctx) }

func (systemService) unregister(ctx context.Context) error {
	packaged, err := oslinux.Unregister(ctx)
	if packaged && err == nil {
		fmt.Fprintln(os.Stderr, "The package kudurru-agent is still there; remove it with the package manager of this system.")
	}
	return err
}
