// Package agent is the root of the Kudurru Agent, the small service that keeps a
// laptop or server on its owner's DNS wherever it is (dev-docs/device-agent.md 11 to
// 15). It holds no code; the programs are in cmd.
//
// From this repository the agent imports only ee/agent/..., internal/deviceproto,
// internal/devicecred and internal/version, and the server never imports ee/agent.
// internal/boundary holds both rules, and the list of reviewed third-party modules, for
// Linux, Windows and macOS. Build tags exist only in cmd, ipc, store and platform/os*.
// Package engine and package stub start no processes and use no system calls.
// Everything builds with CGO_ENABLED=0. README.md has the map of the packages.
package agent
