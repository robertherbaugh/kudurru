# Block services and enforce safe search

A policy can block a full service, such as YouTube, or a full category, such as games.
It can also make search engines show only safe results.

**Before you start:** You need the `operator` or `admin` role and a
[policy](../guide/dashboard/policies.md). Without a license key, use the policy `default`.

## Block a service

1. Open **Filtering** > **Policies** and click the policy.
2. Find **Blocked services**.
3. Find the service with **Search by name or domain**.
4. Click its tile. Click it again to allow the service.
5. Click **Save services**.

![The section Blocked services of a policy with category tabs, a search field and service tiles.](../guide/images/policy-detail-services.png)

*Figure 1. Each tab shows how many services the policy blocks.*

To block all services of a category, turn on **Block the whole category**. This also blocks services that a
later update of the catalog adds. Then click a tile to make an exception for one service.

Some services need a different service. For example, Fortnite signs in through Epic Games.
The page then offers to block both.

### Check the result

```sh
kudurru query www.tiktok.com --client 192.168.1.23
```

The status is `blocked_list` and the list is `service:tiktok`.
The [query log](../guide/dashboard/query-log.md) shows the same values.

### What a block covers

- kudurru blocks the domains of the service and all names below them.
- It does not block shared systems, for example Google and Apple sign-in or cloud storage.
- An [allow entry](../guide/dashboard/domains.md) is stronger. For example, allow `music.youtube.com` and block the rest of YouTube.
- VPN apps connect to IP addresses. The block stops their website and updates, but not a connected tunnel.
- [Pausing blocking](../guide/dashboard/activity.md#pause-blocking) also stops service blocks and safe search.

## Categories

The catalog in kudurru contains 152 services in these categories. The last category, `other`, is for imported services.

| ID | Services | Examples |
|---|---|---|
| `ai` | 19 | ChatGPT, Claude, Google Gemini |
| `social` | 19 | TikTok, Instagram, Reddit |
| `messaging` | 8 | WhatsApp, Discord, Telegram |
| `video` | 18 | YouTube, Netflix, Twitch |
| `music` | 7 | Spotify, SoundCloud |
| `gaming` | 19 | Steam, Roblox, Fortnite |
| `shopping` | 7 | Amazon, Temu |
| `dating` | 8 | Tinder, Bumble |
| `gambling` | 8 | bet365, DraftKings |
| `news` | 5 | CNN, BBC |
| `forums` | 3 | Quora, 4chan |
| `productivity` | 11 | Dropbox, Slack, Zoom |
| `vpn` | 11 | NordVPN, Tor Project |
| `browser-dns` | 2 | Firefox DNS over HTTPS, iCloud Private Relay |
| `crypto` | 7 | Binance, Coinbase |

The catalog has no adult sites. Use the content category **Adult content** for them.

## Keep browsers on this DNS server

Firefox and Apple devices can send queries to a different encrypted DNS service. Your block lists then have no effect.
Before they do this, they ask for a name that a network can refuse. The category **Browser encrypted DNS** refuses these names:

| Service | Names | Effect |
|---|---|---|
| **Firefox DNS over HTTPS** | `use-application-dns.net` | Firefox does not turn on DNS over HTTPS automatically. |
| **iCloud Private Relay** | `mask.icloud.com`, `mask-h2.icloud.com` | The device tells the user that Private Relay is not available on this network. |

Turn on **Block the whole category** in **Blocked services**, or click one service.

kudurru always answers these names with NXDOMAIN when a policy or a list blocks them. The **Block response** has no effect on them,
because [Mozilla](https://support.mozilla.org/en-US/kb/canary-domain-use-application-dnsnet) and
[Apple](https://developer.apple.com/support/prepare-your-network-for-icloud-private-relay/) specify this answer.

This does not change Firefox when the user turned on DNS over HTTPS in its settings. To block the servers of
encrypted DNS and VPN services too, use the content category **Encrypted DNS, VPN, Tor and proxies**.

## Content categories

A content category is a large block list about one topic. Examples are **Gambling**, **Adult content**
and **Encrypted DNS, VPN, Tor and proxies**. The lists come from 2 projects:

| Project | Updates | License |
|---|---|---|
| [HaGeZi](https://github.com/hagezi/dns-blocklists) | Each day | GPL-3.0 |
| [Block List Project](https://github.com/blocklistproject/Lists) | None since July 2026. The project is archived. | Unlicense. Some lists contain lists with other licenses. |

If both projects have a topic, use the list of HaGeZi. A list that gets no updates does not contain new sites.

1. Open the policy.
2. Click **Edit** in **Content categories**.
3. Select the categories and save the change.

kudurru makes a list with a name such as `hagezi-gambling` or `blp-gambling`, downloads it and adds it to the policy.
When you clear the category, the list stays for other policies.

CAUTION: Large lists use much memory on each node. **Malware** has about 2.6 million names and **Threat Intelligence Feeds**
about 1 million. Each needs several hundred MB.

## Safe search

1. Open the policy.
2. Click **Edit** in **Safe search**.
3. Turn on **Enforce safe search**.
4. Select the **Level** for YouTube, **Strict** or **Moderate (YouTube)**. The other engines have one level.
5. Save the change.

kudurru answers the names of these engines with the safe address that the vendor publishes:

| Engine | Names |
|---|---|
| Google | `www.google.com` and the Google domains of other countries |
| YouTube | `www.youtube.com`, `m.youtube.com`, `www.youtube-nocookie.com` and 2 API names |
| Bing | `www.bing.com`, `edgeservices.bing.com` |
| DuckDuckGo | `duckduckgo.com` |
| Brave Search | `search.brave.com` |
| Yandex | `yandex.ru` |
| Pixabay | `pixabay.com` |

The query log shows the status `blocked_safesearch` and a list such as `safesearch:google`.
An allow entry for one of these names turns off safe search for that name.
Browsers with their own secure DNS service, and VPN apps, do not use kudurru. Safe search does not affect them.

## Use a file

```yaml
apiVersion: kudurru.io/v1alpha1
kind: Policy
metadata:
  name: kids
  namespace: default
spec:
  clientGroupRefs: [kids]
  priority: 10
  blockedServices: [youtube, tiktok, roblox]
  blockedCategories: [ai, gambling]
  allowedServices: [huggingface]
  safeSearch: true
  safeSearchMode: moderate
```

`allowedServices` makes exceptions only from `blockedCategories` of the same policy. It does not cancel
`blockedServices` or the block of a different policy.

`GET /api/v1/catalogue/services` lists the service IDs. If the catalog does not contain an ID, kudurru ignores it.
The policy then shows `Degraded` with the reason `UnknownService` or `UnknownCategory`.

## Update the catalog

The catalog is part of kudurru and changes with each release. To use a newer or your own catalog, set its URL.
Restart the nodes after the change.

| Setting | Meaning |
|---|---|
| `blocking.catalogue.url` | URL of a catalog document. Empty uses the catalog in kudurru. |
| `blocking.catalogue.adguardServicesURL` | URL of the AdGuard services file. Empty adds nothing. |
| `blocking.catalogue.refreshInterval` | How often kudurru checks both URLs. The default is 24 hours. |

The public [kudurru-data repository](https://github.com/robertherbaugh/kudurru-data) contains a catalog document that you can
use or change. Use a URL with a full commit ID to keep one reviewed version.

If a document is not correct or not available, kudurru keeps the last good catalog.
`GET /api/v1/catalogue` shows the version, the source and the last error.
To refuse `http` URLs, use [HTTPS-only downloads](download-policy.md).

### Format of your own catalog

```json
{
  "schemaVersion": 2,
  "version": "2026.10.12",
  "license": "Apache-2.0",
  "categories": [{"id": "gaming", "name": "Gaming", "order": 60}],
  "services": [
    {
      "id": "example-game",
      "name": "Example Game",
      "category": "gaming",
      "rules": ["||game.example^"],
      "source": "first-party domains of the service"
    }
  ],
  "safeSearch": [
    {
      "id": "example-search",
      "name": "Example Search",
      "target": "safe.search.example",
      "domains": ["www.search.example"],
      "source": "https://search.example/safe"
    }
  ]
}
```

- An `id` has lower-case letters, digits and dashes. `name` and `source` are necessary.
- `rules` has 1 to 1,000 Adblock rules that block a name. Exceptions and modifiers are not permitted.
- `response` is optional. The value `nxdomain` gives that answer for the names of the service, whatever the block response is.
  Each rule then has the form `||domain^`.
- `requires` and `related` name other services of the document. `note` is a short text for the dashboard.
- A search engine has a `target` name or a list of `addresses`. `moderateTarget` is the second level.
- A document has 4 MiB, 1,000 services and 100 categories at most.

Your document replaces the full catalog of kudurru, also the safe-search engines.

### AdGuard services

AdGuard publishes a file with about 140 services. Its license is GPL-3.0, so kudurru does not contain it.
Your node downloads the file when you set the URL:

```yaml
blocking:
  catalogue:
    adguardServicesURL: https://raw.githubusercontent.com/AdguardTeam/HostlistsRegistry/main/assets/services.json
```

- The dashboard marks these services with **AdGuard · GPL-3.0**.
- If both catalogs contain an ID, kudurru uses its own entry.
- Blocked categories also cover the imported services.
- When you remove the URL, policies that use an imported ID report `UnknownService`.
