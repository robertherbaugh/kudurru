// Package e2e runs the real kudurru server and the real Kudurru Agent together on Linux
// (dev-docs/device-agent.md 16.1). Everywhere else each of the two is tested against a
// stand-in of the other: the agent against package agenttest, the server against the client
// of its own tests.
//
// hack/agent-server-e2e.sh builds the programs and starts each test in a container of its
// own. The container is the laptop. Other network namespaces in it are its home network with
// the server, a café, and a router between them that forwards a port of its public address
// as a home router does. Nothing reaches a real network, and the DNS settings that the agent
// changes are those of the container.
//
// The tests run only with KUDURRU_AGENT_SYSTEM_TESTS=1. KUDURRU_AGENT_E2E names the folder
// with the programs, KUDURRU_AGENT_MODE says how the container resolves names: "file"
// (/etc/resolv.conf) or "resolved" (systemd-resolved).
package e2e
