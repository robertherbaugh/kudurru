// Package linux holds what makes the program a service of a Linux system. The deb and rpm
// packages have these files (.goreleaser.yaml), and "kudurru-agent install" writes the
// embedded ones on a system without such a package (dev-docs/device-agent.md 13 and 15.1).
package linux

import _ "embed"

// The files with the paths of the packages in them.
var (
	// Unit is the systemd unit.
	//go:embed kudurru-agent.service
	Unit string
	// Restore puts DNS right after a stop, without the program.
	//go:embed restore-dns.sh
	Restore string
	// Devices keeps NetworkManager away from the link of the agent, and Network does the same
	// with systemd-networkd.
	//go:embed 80-kudurru-agent.rules
	Devices string
	//go:embed 00-kudurru-agent.network
	Network string
)
