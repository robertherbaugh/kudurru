// Package systemtest checks the agent on a real Windows or macOS: it installs the service,
// enrolls it at a server of its own, resolves names through the system, breaks things and
// removes everything again (dev-docs/device-agent.md 16.2). It sees the agent only from
// outside, through its program, its installer and the settings of the system.
//
// The tests change the machine, need administrator rights and create a second, normal
// user. They run only with KUDURRU_AGENT_SYSTEM_TESTS=1, on a machine that nobody needs
// any more afterwards:
//
//	KUDURRU_AGENT_SYSTEM_TESTS=1 go test -count=1 -v -timeout 40m ./ee/agent/systemtest/
//
// These variables name what is tested. Without the first one the test builds the program
// itself; without the others it leaves the installer out and says so.
//
//	KUDURRU_AGENT_PROGRAM      kudurru-agent or kudurru-agent.exe
//	KUDURRU_AGENT_MSI          the installer package, on Windows
//	KUDURRU_AGENT_MSI_NEWER    one with a higher version, for the upgrade
//
// Linux has tests of its own in package oslinux.
package systemtest
