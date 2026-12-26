package platform

import (
	"errors"
	"slices"
	"syscall"
)

// The errors of Windows Sockets that package syscall has no name for. No other system uses
// these numbers.
const (
	wsaNoAddress   syscall.Errno = 10049
	wsaNoNetwork   syscall.Errno = 10051
	wsaRefused     syscall.Errno = 10061
	wsaUnreachable syscall.Errno = 10065
)

func isAny(err error, errnos ...syscall.Errno) bool {
	return slices.ContainsFunc(errnos, func(e syscall.Errno) bool { return errors.Is(err, e) })
}

// Refused reports whether a machine answered that nothing listens on the port.
func Refused(err error) bool { return isAny(err, syscall.ECONNREFUSED, wsaRefused) }

// NoRoute reports whether this network has no way to an address, for example because it has
// no IPv6. That says nothing about the machine behind the address.
func NoRoute(err error) bool {
	return isAny(err, syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.EADDRNOTAVAIL, wsaNoNetwork, wsaUnreachable, wsaNoAddress)
}
