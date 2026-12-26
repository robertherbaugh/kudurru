package querylog

import "strings"

// DeviceNamePrefix starts the client name of every query an enrolled device
// sent: "device:" and the device's name (dev-docs/device-agent.md 9.2). A
// device is one client by that name, whatever address it came from.
const DeviceNamePrefix = "device:"

// IsDeviceName reports whether a client name in the query log is that of an
// enrolled device.
func IsDeviceName(name string) bool {
	return len(name) > len(DeviceNamePrefix) && strings.HasPrefix(name, DeviceNamePrefix)
}
