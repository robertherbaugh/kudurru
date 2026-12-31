package devices

import "strings"

// InstallersSigned says whether the published installers for Windows carry a signature
// (dev-docs/device-agent.md 15.3). It is the one place that decides their name: the
// commands of the server come from it, and the dashboard reads it off those. Set it to
// true together with the repository variable AGENT_SIGNING_ENABLED; publish.yml refuses a
// release in which the two differ (hack/agent-installers.sh names).
const InstallersSigned = false

// WindowsInstaller is the name under which a release has the installer for x64 or arm64.
func WindowsInstaller(version, arch string) string {
	mark := "_unsigned"
	if InstallersSigned {
		mark = ""
	}
	return "kudurru-agent_" + strings.TrimPrefix(version, "v") + "_windows_" + arch + mark + ".msi"
}
