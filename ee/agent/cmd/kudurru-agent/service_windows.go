package main

import (
	"context"
	"fmt"
	"os"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/oswin"
)

// systemService is the service control manager (dev-docs/device-agent.md 12).
type systemService struct{}

func (systemService) host(ctx context.Context, serve func(context.Context, func(func(context.Context) error)) error) error {
	asService, err := oswin.IsService()
	if err != nil {
		return err
	}
	if !asService {
		return foreground(ctx, serve)
	}
	return oswin.Host(ctx, serve)
}

func (systemService) allowed(o cli.InstallOptions) error { return oswin.Allowed(o.AllowServer) }

func (systemService) register(ctx context.Context, program string, o cli.InstallOptions) error {
	return oswin.Register(ctx, program, o.Packaged)
}

func (systemService) stop(ctx context.Context) error { return oswin.Stop(ctx) }

func (systemService) unregister(ctx context.Context) error {
	product, err := oswin.Unregister(ctx)
	if product != "" && err == nil {
		fmt.Fprintf(os.Stderr, "The program and its service belong to an installer package and are still there. Remove them under Settings, Apps, or with: msiexec /x %s\n", product)
	}
	return err
}
