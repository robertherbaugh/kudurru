# Administrator reference

New to the app? Start with the [short walkthroughs](../README.md).
For one screen, use the [page-by-page dashboard guide](../dashboard/README.md).
This reference covers complete dashboard pages and advanced operations.

This guide is for the people who install, set up and run kudurru. It tells
you how to do each task in the dashboard. Where a task is easier on the
command line, the guide shows the command.

## Chapters

| Chapter | Content |
|---|---|
| [1. Overview](01-overview.md) | Terms, how kudurru decides, roles and the layout of the dashboard |
| [2. Install and first sign-in](02-install-and-sign-in.md) | Start kudurru, sign in and point the network at it |
| [3. Watch the network](03-watch-the-network.md) | Dashboard, query log, long-term statistics and the blocking switch |
| [4. Block lists and domains](04-lists-and-domains.md) | Lists, the Allowlist and the Denylist |
| [5. Groups, clients and policies](05-groups-clients-policies.md) | Decide which rules apply to which device |
| [6. Access requests](06-access-requests.md) | Set up the block page and answer the users |
| [7. Zones and upstreams](07-zones-and-upstreams.md) | Your own DNS names and the external DNS servers |
| [8. System pages](08-system.md) | Nodes, settings, tools and diagnosis |
| [9. People, roles and tokens](09-people-and-tokens.md) | Who can sign in and what each person can do |
| [10. Command line](10-command-line.md) | The `kudurru` command |
| [11. Maintenance](11-maintenance.md) | Back up, restore, upgrade and recover |
| [12. Troubleshooting](12-troubleshooting.md) | Problems and their solutions |
| [13. License and keys](13-license.md) | What the license says, what a key unlocks and how to put a key on a node |

## Which chapter do I need?

| I want to | Go to |
|---|---|
| Start kudurru for the first time | [Chapter 2](02-install-and-sign-in.md) |
| Block advertisements | [Chapter 4](04-lists-and-domains.md#create-a-block-list) |
| Allow one site that a list blocks | [Chapter 4](04-lists-and-domains.md#allow-a-name) |
| Give children different rules | [Chapter 5](05-groups-clients-policies.md) |
| Filter a laptop on every network | [Keep your filtering on a laptop](../devices/README.md) |
| Block a service, for example YouTube | [Chapter 5](05-groups-clients-policies.md#block-services) |
| See why a name was blocked | [Chapter 3](03-watch-the-network.md#find-out-why-a-name-was-blocked) |
| Answer a user who asks for a site | [Chapter 6](06-access-requests.md#answer-a-request) |
| Make a local name, for example `nas.home.arpa` | [Chapter 7](07-zones-and-upstreams.md#create-a-primary-zone) |
| Change the DNS servers that kudurru asks | [Chapter 7](07-zones-and-upstreams.md#create-an-upstream-group) |
| Find answers without a DNS provider, with DNSSEC | [Chapter 7](07-zones-and-upstreams.md#resolve-names-from-the-root-servers) |
| Give a colleague access | [Chapter 9](09-people-and-tokens.md) |
| Recover a lost admin password | [Chapter 11](11-maintenance.md#recover-a-lost-admin-password) |
| Back up kudurru | [Chapter 11](11-maintenance.md#back-up) |
| Put a license key on a node | [Chapter 13](13-license.md#put-a-key-on-a-node) |
