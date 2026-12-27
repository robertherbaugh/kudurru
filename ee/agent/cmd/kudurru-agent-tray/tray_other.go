//go:build !linux && !windows

package main

import (
	"context"
	"errors"
)

func show(context.Context, dialer) error {
	return errors.New("there is no status icon for this system yet; use: kudurru-agent status")
}
