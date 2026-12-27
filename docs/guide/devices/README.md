# Keep your filtering on a laptop

At home, your router tells each client to use kudurru. A laptop that leaves the
house gets the DNS of the next network. The kudurru agent changes that: the
laptop keeps using your server at home, in a café and on a phone hotspot.

A laptop with the agent is a **managed device**. It has its own key, so your
server knows it on every network. It keeps the policies of its client group.

| Step | What you do |
|---|---|
| [1. Before you start](before-you-start.md) | Check your node, your license key and the laptop |
| [2. Add your first laptop](add-laptop.md) | Install the agent, connect it and see it in the dashboard |
| [3. Use the laptop away from home](away-from-home.md) | Open one port on your router and test with a phone |
| [4. What the colors mean](status-colors.md) | Read the state on the laptop and in the dashboard |
| [5. Pause and sign-in pages](pause-and-sign-in.md) | Use the Wi-Fi of a hotel, and stop filtering for a short time |
| [6. Remove a device](remove-device.md) | Take a laptop out, or cut off a lost one |

## Which laptops work

| System | State in this version |
|---|---|
| Linux with systemd (Debian, Ubuntu, Fedora and similar) | Ready to use. The tests on Fedora ran without SELinux. |
| Windows 10 (22H2) and Windows 11 | Preview. Tested on virtual machines with Windows Server 2025, not on a laptop. |
| macOS 15 or later | Preview, without an installer. Tested on virtual machines, not on a laptop. |

CAUTION: Do not use a preview on a computer that you need every day. A defect
in the agent can leave the computer without DNS until you remove the agent.

There is no agent for phones and tablets. See
[Devices without the agent](../../deploy/devices-maintenance.md#devices-without-the-agent)
for a different way, which has limits.

## What the agent does not do

- It filters names. It is not a VPN, a firewall or a virus scanner.
- The network that the laptop is in still sees which addresses the laptop connects to.
- A browser with its own encrypted DNS goes past the agent.
- A person with administrator rights on the laptop can remove the agent.

Your server records the names that the laptop asks for, on every network. Tell
the people who use the laptop. They can read it on the laptop too.

For more than a few laptops, read [Enroll and manage many laptops](../../deploy/devices-fleet.md).
It covers approval, enrollment with a sign-in, and installation without a person.
