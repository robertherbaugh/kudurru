//go:build !linux

package clientlink

import "errors"

func readNeighbors() ([]neighbor, error) { return nil, errors.ErrUnsupported }

func readNetworks() *networks { return &networks{} }
