---
title: Move from Blocky
linkTitle: From Blocky
description: Convert the Blocky configuration file and look for the losses.
weight: 22
---

kudurru converts a part of the Blocky configuration on your computer. Blocky continues to answer the network.

1. [Prepare kudurru](/migrate/cutover/#prepare) and copy the Blocky configuration and list files.
2. Make a preview and read its `warnings`:

   ```sh
   kudurru import blocky --file config.yaml -n default -o json > preview.json
   ```

3. Import it as in [Convert offline](/migrate/offline-config/#import).
4. [Test and change the network](/migrate/cutover/#validate).

| Moves | Does not move |
|---|---|
| Upstream groups and simple conditional routes | Conditional fallback and query rewrites |
| Lists from a URL or in the file, with allow-only groups | Lists in local files |
| Clients by IP address or subnet | Clients by name |
| `customDNS.mapping` with IP addresses | Automatic reverse records and zone text |

- If a list group has a schedule or a list that does not move, its policy gets no lists. Add them by hand before you import.
- Each mapping becomes a zone. kudurru answers for the full suffix, before blocking.
