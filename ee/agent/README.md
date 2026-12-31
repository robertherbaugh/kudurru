# Kudurru Agent

The service that keeps a laptop or a server on its owner's DNS wherever it is.
The specification is [dev-docs/device-agent.md](../../dev-docs/device-agent.md),
sections 5 (protocol) and 11 to 16. The
[enterprise license notice](../LICENSE.md) governs this directory. How server and
agent work together, with diagrams, is in
[dev-docs/architecture/devices.md](../../dev-docs/architecture/devices.md); how to run it is in
[docs/deploy/devices.md](../../docs/deploy/devices.md).

## Installation from an archive

Each archive holds the program and `kudurru-agent-tray`, the status icon, which on
Windows and macOS also has a window. An
installation changes no DNS setting; that begins with the enrollment.

```sh
sudo ./kudurru-agent install            # on Windows as administrator
sudo ./kudurru-agent enroll -           # asks for the link
kudurru-agent status
sudo kudurru-agent uninstall            # puts the DNS settings back
```

On Debian, Ubuntu, Fedora and their relatives use the deb or the rpm instead, and
on Windows the MSI. The archives for Windows and macOS are preview builds; macOS
needs `install --preview`, which also makes an application from `kudurru-agent-tray`.

## Packages

| Package | What it does |
|---|---|
| `cmd/kudurru-agent` | The program: connects the parts below with the system |
| `cmd/kudurru-agent-tray` | The status icon, and the window of Windows and macOS. `model.go` and `window.go` decide what is shown and where, on every system; `tray_*.go` and `window_*.go` draw it with the controls of one system |
| `cli` | The commands (11.8). Everything they need from the system is in `cli.Env` |
| `engine` | The core: states, enrollment, race, breaker, settings, status report, sign-in pages, steering and its proof, diagnosis. No build tags, no processes, no system calls |
| `stub` | The DNS server on the loopback address: routing (11.4), caches, forwarder, NAT64. The same rules as `engine` |
| `pin` | The two trust rules (5.5) |
| `store` | The files of the state folder, the journal, the managed policy |
| `ipc` | The control protocol with its limits, over Unix sockets and named pipes |
| `platform` | The interface to the operating system and the findings of the diagnosis. `platform/oslinux`, `oswin` and `osdarwin` implement it, `platform/fake` is a whole computer and its network in memory. `platform/desktop` has what the adapters share: collecting events and the watchdog |
| `agenttest` | A small kudurru server with the real protocol types, for tests |
| `systemtest` | The test of the whole agent on a real Windows or macOS |
| `e2e` | The test of the real agent with the real server: enrollment, outages, roaming, a license that ends, clusters, the edge, networks without IPv4. `hack/agent-server-e2e.sh` runs it |
| `packaging/linux` | The systemd unit, the script that restores DNS without the agent, and what deb and rpm run. The program carries the same files for `install` |
| `packaging/windows` | The MSI, built on Linux |
| `packaging/mdm` | Examples for Intune, Group Policy and Ansible |

One goroutine per task and one mutex for the state: every change goes through
`Agent.change`, which decides anew (`engine.Decide`, the table of 11.2) and
publishes a `stub.Plan` for the queries and an `ipc.Status` for people. Nothing
waits while it holds the mutex.

## Rules

- From this repository the agent imports only `ee/agent/...`,
  `internal/deviceproto`, `internal/devicecred` and `internal/version`.
  `internal/boundary` holds that and the list of reviewed modules.
- Section 11.10 is not advice. A change that touches a path, another program, a
  foreign value or a control endpoint comes with its test.
- The log holds server addresses and never a query name, a credential, a token,
  an enrollment link or the name of a Wi-Fi. Errors of a decoder can quote what
  they read, so they are not passed on.
- A text of a server, a network or another program goes through `ipc.PlainText`
  before anybody sees it.
- "Protected" is a proof: the server accepts the device, and since the last
  steering a query of the system has arrived at the stub.
- A query has 4 seconds, all waiting included. A wait that is new in its path
  belongs to that budget (`queryMax` in `stub`).
- An answer that comes late says nothing about the present: a race, a probe or a
  query can end after the network, the settings or the enrollment has changed.

## Linux

| | With systemd-resolved | Without |
|---|---|---|
| Steering | A link `kudurru0` with the domain `~.` and the stub as its server | `/etc/resolv.conf` with the stub; the original is kept in the state folder, and as a comment in the file itself |
| Open group, after a crash | The link is a TUN device without persistence, so it goes with the process | `restore-dns.sh`, which systemd runs after every end |
| Closed group, after a crash | The link is of the kind `dummy` and stays, so no name leaves the computer. After a reboot the agent makes it again | The file stays |

- systemd-resolved prefers a longer domain of another link to `~.`. So the agent
  takes the domains of other links away, writes them into the journal first, and
  asks the servers of those links for the names that the settings call internal.
  `~taken.kudurru-agent.internal` on such a link says that its domains are taken.
- `/etc/resolv.conf` belongs to the agent only while its first line is the marker.
  When somebody else writes the file, the agent takes the new content as the
  original and writes its own again; after five times in a minute it
  stops for a while and reports who does that.
- Strict mode is one table of nftables, `inet kudurru_agent`, replaced as a whole.
- Every step is in the journal before it happens. `TestKilled` ends the process
  before each of them, in every combination of old and new steering.
- Everything the agent leaves in the system bears its name. So `Release` cleans up
  without the journal, too; only what the domains of other links were is lost then.
  The core sets a damaged journal aside as `journal.damaged.json` and goes on.
- A full disk stops nobody from giving DNS back: the original of `/etc/resolv.conf`
  is shorter than the file of the agent, so it fits in its place.
- `80-kudurru-agent.rules` and `00-kudurru-agent.network` keep NetworkManager and
  systemd-networkd away from the link.

## Tests

```sh
make agent-test                                        # all of it
go test ./ee/agent/engine -run TestLife                # one life of the agent
go test ./ee/agent/cli -run TestAgentCLIReferenceDrift -update-agent-cli-reference
make agent-size                                        # all targets and the size budget
```

Most tests run a complete agent on `platform/fake` against `agenttest` inside a
`testing/synctest` bubble: hours pass in milliseconds, and no test touches the
DNS settings, the network or the clock of the machine. A test of the engine
starts with `inWorld` (`engine/world_test.go`), one of the whole program with
`onComputer` (`cmd/kudurru-agent/main_test.go`). `fake.Machine.KillAt` ends the
process at any step of the journal. `engine/outage_test.go` measures every query
while the network comes and goes; `TestStorm` does it in a random order that a
seed repeats.

The adapters and the whole agent are tested on real systems:

| Command | What it does |
|---|---|
| `hack/agent-linux-e2e.sh containers` | The real program in containers: systemd-resolved, a file, and a mounted file as Docker makes it |
| `hack/agent-linux-e2e.sh systemd` | The same with systemd as process 1, and the unit, its sandbox and the watchdog |
| `hack/agent-server-e2e.sh [TestHome ...]` | Agent and server, each test in a container of its own with network namespaces as its networks; about 8 minutes for all |
| `hack/agent-package-smoke.sh DIST` | Installation, upgrade and removal of the deb on Debian and the rpm on Fedora |
| `go test ./ee/agent/systemtest` | Windows and macOS, on a disposable machine only (`systemtest/doc.go`) |

The Linux tests need Docker, and change nothing on the machine that starts them.
Where systemd cannot be process 1 in a container, `hack/agent-machine.sh` starts a
virtual machine in one, which needs no KVM. `.github/workflows/agent.yml` runs them,
except the packages (`packages.yml`) and the test with the server (`devices-e2e` in
`ci.yml`).
