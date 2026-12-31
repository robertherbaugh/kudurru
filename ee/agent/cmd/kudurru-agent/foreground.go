//go:build !linux

package main

import "context"

// foreground is the host of a system, or of a moment, without a service manager.
func foreground(ctx context.Context, serve func(context.Context, func(func(context.Context) error)) error) error {
	return serve(ctx, func(func(context.Context) error) {})
}
