# DHCP leases and cutover

This page explains where kudurru keeps the leases, how to move them, and how to change from an old DHCP server.
To see the leases, open **DHCP** > **Leases**. **Lease state** shows if an address is leased, offered or in quarantine after a conflict.

<a id="lease-durability-and-backups"></a>

## Lease storage and backup

kudurru stores each lease before it answers the client. A restart keeps all leases.

On SQLite, the DHCP data is in the data directory, separate from the other objects:

| File | Content |
|---|---|
| `dhcp.db`, `dhcp-<scope>.db` | Leases, and the options and reservations of a scope |
| `dhcp-settings.json` | The setup that you saved in the dashboard |
| `.dhcp-dns-claims.sqlite` | The owner of each lease name |
| `dhcp-raft` | The state of [failover](dhcp-failover.md) |

CAUTION: `kudurru backup` and a lease export do not contain the DHCP setup of a SQLite node.
Stop the node and copy the full data directory. The files belong together.

CAUTION: Do not delete a lease file or restore an old copy while clients have newer leases. kudurru can then give their addresses to other clients.

On Kubernetes, the leases are `DHCPLease` objects. `kudurru backup` contains the scopes but not the leases.

### Remove or rename a scope

On SQLite, a scope with a new name starts with an empty lease file. The old leases do not move.
If a removed scope still has active leases, offers or quarantined addresses, DHCP does not start.

Wait until they expire before you remove or rename a scope. If DHCP does not start, add the scope again with its old name and restart the node.

A shorter lease time does not make a current lease shorter. The address stays with the client until the first expiry time.
The dashboard cannot delete one lease. A lease ends when it expires or when the client releases it.

## Lease import and export

You need the `admin` role to import. The roles `auditor` and `operator` can export.

- **Export leases** saves one scope as JSON in the kudurru format.
- **Import leases** accepts this JSON or a dnsmasq lease file, with 4 MiB at most.

To import:

1. Create the scope with the same name and subnet, and make sure that it runs.
2. Open **DHCP** > **Leases** and select the **Scope**.
3. Click **Import leases**.
4. Select the **Lease format** and paste the content in **Lease data**.
5. Click **Import leases** and read the result.

Rules for the import:

- One wrong line stops the full import. kudurru skips expired leases.
- An import never takes an address from a client or a reservation, and never makes a lease shorter.
- Leases without an end time are not supported.
- An import has no options and no reservations. Add them to the scope yourself.
- In JSON from the API, use only the content of `document`.

On Kubernetes, the scope does not answer clients during the import. After 5 minutes, kudurru stops and removes the imported leases.
Divide a very large file into parts.

<a id="first-cutover-and-acceptance"></a>

## Change from an old DHCP server

The walkthroughs have the steps for [Linux](../guide/dhcp/activate.md) and [Kubernetes](../guide/dhcp/kubernetes/check.md). Plan these points first:

1. Save the options, reservations and leases of the old server.
2. Choose what to do with the old leases.
3. Stop the old server before kudurru answers clients.
4. Test one client, then a second client and a client with a reservation.
5. Test each subnet and each relay separately.

| Old leases | Method |
|---|---|
| You can export them in a supported format | Import them before clients can reach kudurru. |
| You cannot export them | Use a pool that does not include the old addresses, or wait until the old leases expire. |

If a configuration file has the scopes, check the file before the change:

```sh
kudurru --config /etc/kudurru/kudurru.yaml config show > /dev/null
```

The command prints an error for a wrong value. It does not check the setup that you saved in the dashboard, or the network.

For each test client, check these results:

- The address, subnet mask, router, DNS servers and lease time are correct.
- The local name and its PTR record resolve, if you use lease names.
- The client can renew its lease, also after a restart of kudurru.

### Go back to the old server

CAUTION: The old server does not know the leases that kudurru made. It can give their addresses to other devices.

1. Export the leases from kudurru.
2. Stop DHCP in kudurru. On SQLite, turn off **Enable DHCP after restart** and restart the node.
3. Exclude the addresses of the active leases from the pool of the old server, or add them there.
4. Start the old server.
