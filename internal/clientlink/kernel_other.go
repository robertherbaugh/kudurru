//go:build !linux

package clientlink

import (
	"errors"
	"net/netip"
)

func readNeighbors() ([]neighbor, error) { return nil, errors.ErrUnsupported }

func onLink(netip.Addr) bool { return false }
