# Provenance: catalogue icons

The logos come from 4 projects. Each has a section below with its license, its
commit and a row for each file.

| Project | Files | License | License text in this directory |
|---|---|---|---|
| [Dashboard Icons](https://github.com/homarr-labs/dashboard-icons) | 100 | Apache-2.0 | `LICENSE` |
| [Simple Icons](https://github.com/simple-icons/simple-icons) | 50 | CC0-1.0 | `LICENSE-simple-icons` |
| [Lobe Icons](https://github.com/lobehub/lobe-icons) | 16 | MIT | `LICENSE-lobe-icons` |
| [selfh.st Icons](https://github.com/selfhst/icons) | 9 | CC-BY-4.0 | `LICENSE-selfhst-icons` |

| Field | Value |
|---|---|
| Files | `*.svg` (this directory), embedded into the kudurru binary by `internal/listdata/catalogue` (`go:embed`) and served as `GET /api/v1/catalogue/icons/{slug}.svg` |
| Purpose | logos of the blocked services and safe-search engines of the catalogue (`icon` in `catalogue.json`) and of well-known upstream DNS providers, shown by the dashboard |
| Size | 175 files, 286,459 bytes |
| Trademarks | the logos are trademarks of their owners. None of the 4 licenses grants trademark rights. kudurru shows a logo only to identify the service, search engine or DNS provider it names; no endorsement is implied. |
| Credit | `NOTICE` and the dashboard's `third-party-licenses.txt` name the 4 projects, their licenses and the changes made here. CC-BY-4.0 requires this for the selfh.st files, and MIT requires the copyright line of LobeHub. |
| Optimized files | the files marked `svgo` were run through svgo 4.0.0 (`multipass`, `preset-default`, `removeScripts`, `removeXlink`, `removeDimensions`, `removeAttrs` of `on*`). No upstream file contained a script, an event handler or an external reference. `TestIconsSafe` keeps it so. |
| Color | `fill #rrggbb` means that the color was set here, because the upstream file has none (it draws black). The color is the one Simple Icons records for the brand. Artwork that is too dark for a dark background has a second file `<slug>-light` in white. |
| No logo | the 4 projects have no logo for: BBC, bet365, Betway, Bumble, Bybit, Character.AI, Crypto.com, CyberGhost, DraftKings, FanDuel, Fox News, Grindr, Hinge, Hotspot Shield, Kraken, Lemon8, Match.com, Plenty of Fish, Pluto TV, PokerStars, Psiphon, SHEIN, Stake, TunnelBear, William Hill and Windscribe. The dashboard draws a monogram for them. |

## Dashboard Icons

SPDX-License-Identifier: Apache-2.0

| Field | Value |
|---|---|
| Upstream repository | https://github.com/homarr-labs/dashboard-icons |
| Upstream commit | `104a791794ef68b31bfecac676ddace8c223fd27` (main, 2026-10-11T09:30:25Z); for `firefox` and `valorant-icon` `d48edaaa9ee9ba390294d558e30497944d43532a` (main, 2026-12-30T11:20:42Z) |
| Fetched | 2026-10-11 and 2026-10-12; `firefox` and `valorant-icon` 2027-01-01 |
| License | Apache-2.0, Copyright (c) 2024 Bjorn Lammers, Meier Lukas, Thomas Camlong and Homarr Labs (`LICENSE`, copied from the first commit; SHA-256 `e58a8fa57781d1dc7158b333b68c99461031fd2c25dfbd23eac15a8e984cae56`) |
| Trademarks | As the upstream README puts it: "All product names, trademarks, and registered trademarks are the property of their respective owners. Icons are used for identification purposes only and do not imply endorsement." The license grants no trademark rights (section 6). |
| Modifications | the files marked `svgo`; the others are byte-identical to upstream. `prime-video-light` is made here from `prime-video`: the dark word is white. `google-gemini` uses SVG filter primitives (feGaussianBlur, feFlood, feBlend), which compute from the document only. |
| Not used | `minecraft.svg` and `hugging-face.svg` (over the 16 KiB per file this directory allows), `wetransfer.svg` (an embedded raster image), `eleven-labs.svg` (a white wordmark), `fortnite.svg` and `roblox.svg` (wordmarks that are too small to read in a tile): another project below has a better file. `claude-ai-light.svg` and `claude-ai-dark.svg` are PNG files under an .svg name upstream. `meta` (Meta's company logo) stands for Meta AI. |

| Slug | Upstream file | Bytes | Changes | SHA-256 | Used for |
|---|---|---|---|---|---|
| `4chan` | `svg/4chan.svg` | 11860 | svgo | `b919d59f691ae22648f6a4765d44f1ac546f3b4107bd6e10af14b8ece76fc9df` | service 4chan |
| `adguard-home` | `svg/adguard-home.svg` | 672 | unmodified | `4a65b23ae16bf700f35139e2c10a5f731a32530f2db832abd5612be2523b1f9f` | upstream provider AdGuard DNS |
| `aliexpress` | `svg/aliexpress.svg` | 828 | svgo | `27c6abc93785a19c0648b22a09218d3e1149563b4138e1d884cfab9c1463c565` | service aliexpress |
| `amazon` | `svg/amazon.svg` | 2221 | svgo | `2636276071a6d0916a52e45ba8e66c0543db956010fb27f00e5d03166cb2a8e3` | service amazon |
| `amazon-light` | `svg/amazon-light.svg` | 2269 | svgo | `7826055997df8031db05731235067238a9076a2e5eba8ab5efe53be4624490e8` | `amazon` on dark backgrounds |
| `apple-music` | `svg/apple-music.svg` | 2122 | unmodified | `e2ef7e7f0b608eedd0af93bce3ad0cf208628ec67650d9b16052c5bdc47dad69` | service applemusic |
| `apple-tv-plus` | `svg/apple-tv-plus.svg` | 823 | unmodified | `dcfd56cfd5502524617588fbee79b05f3eeb5180135de5307bf035515d42b28c` | service appletv |
| `apple-tv-plus-light` | `svg/apple-tv-plus-light.svg` | 835 | unmodified | `cca92ccfc0d8b34a0383988919377c4a1aca57af87d845757fe1dba4a6ec8c54` | `apple-tv-plus` on dark backgrounds |
| `bilibili` | `svg/bilibili.svg` | 2956 | svgo | `e375d93b5189471102b1019f9033743df4bcc87396cafbd3232d69f8dbafa681` | service bilibili |
| `bing` | `svg/bing.svg` | 5317 | svgo | `94afd95c01214f3f4f8ef46bf1e2e89fa6093ad1c82806f978a4e1206f4e8e66` | safe-search engine bing |
| `bluesky` | `svg/bluesky.svg` | 525 | unmodified | `0cfadae29283a01d2023f1a13fd9da77935921c6185d4eef0f52aa2d0147a14d` | service bluesky |
| `box` | `svg/box.svg` | 1087 | unmodified | `ff5d8ff316b1e2cc32c5a511d965bbdea75598a71474235538bed6744241e07d` | service box |
| `brave` | `svg/brave.svg` | 3086 | svgo | `21903b1a967c3d7379626dca8df0843e34dbc3b8ff243e021f1b771f3c800357` | safe-search engine brave |
| `chatgpt` | `svg/chatgpt.svg` | 871 | svgo | `f8380191fd4c30007556e5634161d5978a4e00bd5e05beff899502417cdf88b4` | service chatgpt |
| `cisco` | `svg/cisco.svg` | 1755 | svgo | `94abf1ba7472d34f9a1c62d3a8c1796c10378a6ac19adaaf26d7c6d164db6817` | not used since `opendns` (kept because its URL is public) |
| `claude-ai` | `svg/claude-ai.svg` | 2153 | svgo | `eb8ce5a69e36ed034c9141095b8ab7e5e6853be3625983724c9ae9a8fb65207d` | service claude |
| `cloudflare` | `svg/cloudflare.svg` | 1216 | unmodified | `8d1880046ed223ffb4ca660d4f52cff986d6db310e25d87cd82eccd024b461f5` | upstream provider Cloudflare |
| `control-d` | `svg/control-d.svg` | 643 | svgo | `3cf475343f693ef87a630bfbac964d90d538ff9388370f54b0c43fdc313752d1` | upstream provider Control D |
| `control-d-dark` | `svg/control-d-dark.svg` | 643 | svgo | `cb3e26bb8b4b2cb98a559900f621f7df7da0fc949ee584169114fe1b6a44b7bb` | `control-d` on dark backgrounds |
| `crunchyroll` | `svg/crunchyroll.svg` | 1594 | svgo | `d7606d6d581972e6a7e4385aa6671b769f26374bbdc46a612d713e1af93023cf` | service crunchyroll |
| `deepseek` | `svg/deepseek.svg` | 2365 | svgo | `109fb1a61f4e57651cb0200c5b8ddaa22808921a193b3069b92b421b2840730b` | service deepseek |
| `deezer` | `svg/deezer.svg` | 1200 | svgo | `b75eeea00d2367b39378deb44482fdff9f6e0a17202b8c1defe6d20f150a66ce` | service deezer |
| `discord` | `svg/discord.svg` | 779 | unmodified | `c04059c1d13d99239ebd0b7df807e8c3d2f46439bd18a70c5fd3a0631bd7b310` | service discord |
| `disney-plus` | `svg/disney-plus.svg` | 5710 | unmodified | `cdc480ea45b4fe48c3503e118d763f959ec9affdb645c1a71467b24b108a15ee` | service disneyplus |
| `dropbox` | `svg/dropbox.svg` | 417 | unmodified | `16fd819b4f0deac21770d225828f8e0789492f9209a0984a850169776778a43f` | service dropbox |
| `duckduckgo` | `svg/duckduckgo.svg` | 5108 | svgo | `85365c95f2d3762774bb64ecf820a59285e57d4252f5803e649c004e0282bc95` | safe-search engine duckduckgo |
| `ebay` | `svg/ebay.svg` | 1574 | svgo | `1e908c966f78db561ffe664835a3792fd01bdde0ac7a7191d990fbed2034a923` | service ebay |
| `electronic-arts` | `svg/electronic-arts.svg` | 527 | unmodified | `7c5152ec421a7c3cfc4dd8809cb555fe94bf5f56a2b27a3a3a4ab6f796c89a78` | service ea |
| `epic-games` | `svg/epic-games.svg` | 7055 | svgo | `8f92a7a51832c4c9536985b9c24cff495051b3aead1dda9d98e0e9b2a9fd4429` | service epicgames |
| `expressvpn` | `svg/expressvpn.svg` | 518 | svgo | `ed9bf83edcb1b9974b787fd188d6abaa3de0273082ef42234640c4182711ad46` | service expressvpn |
| `facebook` | `svg/facebook.svg` | 758 | unmodified | `d2963ecd06de4e61d9cdae95b464d5055a289122c9726793f5a7485386f7fe66` | service facebook |
| `firefox` | `svg/firefox.svg` | 10699 | svgo | `c45a7698dbf9a72a89c20f7c00d2863684a64ba660a42c5513c200d01a780647` | service firefox-doh |
| `google` | `svg/google.svg` | 817 | unmodified | `b68e01a0dd2b0cc6a3bcb9d61419f39a7722dd88517bfbf2904214a6d84aa2f3` | safe-search engine google; upstream provider Google Public DNS |
| `google-drive` | `svg/google-drive.svg` | 800 | unmodified | `963477d7e4a0b0d8865dd7aec8e27d8fd9c3a4b4f2e5b81f9df8581f9f2eca11` | service googledrive |
| `google-gemini` | `svg/google-gemini.svg` | 7661 | svgo | `7fdc195ecfff4eddcd10049401665e590a4e470d28f8ec47a39d63a1ad1a4bea` | service gemini |
| `grok` | `svg/grok.svg` | 685 | svgo | `d9347cdf64ffef9aaf19d1f7f1866b29d0c726bdf5c36e65f41e8aac96916145` | service grok |
| `grok-dark` | `svg/grok-dark.svg` | 685 | svgo | `24376f39f78a1f8f329046a33f9749ed9457c716615e5968df77c15e48834b50` | `grok` on dark backgrounds |
| `hbo` | `svg/hbo.svg` | 991 | svgo | `0f6db3cfa76723733dd75c2b32910e9a2a012ff900e9da2fcc9767a9e0aea31f` | service max |
| `hbo-light` | `svg/hbo-light.svg` | 1015 | svgo | `dacc693c7f0cc1c4c97017377e64feb5ae2e6a4c5c703aa55ff43613de651cdd` | `hbo` on dark backgrounds |
| `hulu` | `svg/hulu.svg` | 819 | unmodified | `b1edb8d6ffa25fa030d9dbba46f0f686e6873d3d35b5f4cddc73dc913823b7e1` | service hulu |
| `icloud` | `svg/icloud.svg` | 941 | svgo | `69b0bec74dd50a7d38cfae09e4fd6eb19cf7caebe195425bb5abdd19e939e769` | services icloud and icloud-private-relay |
| `instagram` | `svg/instagram.svg` | 3285 | unmodified | `2c1ad008f5d7f2abd8f7aa1b7f1c7c87859efb0204aee8f5bc88d12567179550` | service instagram |
| `kick` | `svg/kick.svg` | 339 | unmodified | `4cb7b56d98e3a9466d8755ebd02b186544cfaed5bfbea0acf7e7d82764675764` | service kick |
| `linkedin` | `svg/linkedin.svg` | 627 | unmodified | `67f08e714e9a8a06288f1d7adc7e9840c450c11f8af6fb1847425fc7f186ca1b` | service linkedin |
| `mastodon` | `svg/mastodon.svg` | 1421 | unmodified | `c5d0bbb046587569e575ebda4ae9f32da308f6ecfebe0b84ed0c615b974bc969` | service mastodon |
| `mediafire` | `svg/mediafire.svg` | 848 | svgo | `c817e715ca2bd3459087b06e52a4538c80fdc7585498c8528671642585c83452` | service mediafire |
| `mega-nz` | `svg/mega-nz.svg` | 237 | svgo | `fb53a2cb7910ee386bc64e73b1e2fe71a4a2bf63a161a87762c792e567c7febe` | service mega |
| `meta` | `svg/meta.svg` | 1901 | svgo | `68219ee71b87ad98b3fedc5d63490738754982d3b58334e58e51e6bb34526d67` | service metaai |
| `microsoft-copilot` | `svg/microsoft-copilot.svg` | 3286 | svgo | `ce37af3526c6f863c249762f0d65700c11d3c2faf2ac522752ac085385b8e991` | service copilot |
| `microsoft-onedrive` | `svg/microsoft-onedrive.svg` | 5600 | svgo | `c1782ed73404c3a9a2a35e07496ebaa7db6e890a3cf66fb499098c904333b83c` | service onedrive |
| `mistral-ai` | `svg/mistral-ai.svg` | 2081 | svgo | `28da2b326214d98bd40d285aa91b9cc4e954dfc106d236d9b9564c4cdbf2c934` | service mistral |
| `mullvad` | `svg/mullvad.svg` | 2040 | unmodified | `dff18d10f95bbae43d251bf84e467e6d045b3c7fb66fdd9151fe72801ab76f62` | upstream provider Mullvad DNS |
| `netflix` | `svg/netflix.svg` | 3338 | svgo | `85acd5201c6f409da67b9dfa3d861ca56883f63b031e1f04683d73da4fd5a06d` | service netflix |
| `nextdns` | `svg/nextdns.svg` | 923 | unmodified | `3526f19120fa80d0f43cee90f7b85ae3abcd5eb83889270ba17c0009fc119353` | upstream provider NextDNS |
| `nintendo-switch` | `svg/nintendo-switch.svg` | 1672 | svgo | `487fc20fa91e7c893c587aca53f7658d5f0b5e18f79580ca398f9328e40ce662` | service nintendo |
| `nordvpn` | `svg/nordvpn.svg` | 298 | unmodified | `77548d4543437429217f34d9a7506e279cba920f376c5ee9ae84693c35c0aa24` | service nordvpn |
| `notion` | `svg/notion.svg` | 1141 | unmodified | `b98fea4bc3f3259c6907a40dae994c959c3240d7ee4b4afea144a555c638f6c2` | service notion |
| `paramount-plus` | `svg/paramount-plus.svg` | 2394 | svgo | `81b593a258773c994006dfbecff00493a61fd8d486653881afaba524ab170efe` | service paramountplus |
| `peacock` | `svg/peacock.svg` | 1139 | unmodified | `3e25492d3da3a2753c3eef6f0525d13a89de7e3ba42aecaf83c00f73c1919b89` | service peacock |
| `peacock-light` | `svg/peacock-light.svg` | 1151 | unmodified | `6d182d04bf2f327edaa7d38c157a4689558cd8e56d846800dad1c23d1b97fe9e` | `peacock` on dark backgrounds |
| `perplexity` | `svg/perplexity.svg` | 509 | svgo | `bd2e9d3102dfb96b27ffb90214d771ddc408a3f4844fa6b1ed29db1afb35e302` | service perplexity |
| `pinterest` | `svg/pinterest.svg` | 992 | unmodified | `e3f1783f07a0add791adcbc86eabd009717691e0c541b97c23364e2b11b19dd8` | service pinterest |
| `playstation` | `svg/playstation.svg` | 1240 | unmodified | `7e0e9f79bbc01cb128cbc05f90c6199472f29babf48193bc8c7585ff65dd68cf` | service playstation |
| `plex` | `svg/plex.svg` | 191 | unmodified | `ae6e754dc2644c7ad6b41853cdac75812ccaeed4c2f08fcd88d81e2f3ec01dba` | service plex |
| `plex-light` | `svg/plex-light.svg` | 188 | unmodified | `65108e09609b3788fa56e7d289652517b666029d64a9511ebd9285f9737ccc8d` | `plex` on dark backgrounds |
| `prime-video` | `svg/prime-video.svg` | 6821 | svgo | `ee33b66b0e97d0baf5b774b6fa71c465896eb8fab76fb7b8d2c2d03a5a9ad54f` | service primevideo |
| `prime-video-light` | `svg/prime-video.svg` | 6821 | svgo, #232f3e set to #ffffff | `fedfedb3b89c030cc9e95dfd9f9c6f45af0b4d14c6bff8c2666a785eeadfd515` | `prime-video` on dark backgrounds |
| `private-internet-access` | `svg/private-internet-access.svg` | 3474 | unmodified | `4ec34356dd412ba5d81d90e301ccbf11fbd761d7d08c99be9f3344c6578cc880` | service privateinternetaccess |
| `proton-vpn` | `svg/proton-vpn.svg` | 1033 | unmodified | `70155118c7b1e0fbcd26723dd15e118d2e79bffd447a3fafa63631ccf7b3e997` | service protonvpn |
| `reddit` | `svg/reddit.svg` | 973 | unmodified | `6af5a5941885fbe62ea15eca389b608ce06ea89d42ec43d1de827cfe82ef6880` | service reddit |
| `riot` | `svg/riot.svg` | 2036 | svgo | `daf3e105dbeb5971a1b9fa49394290639fb28c721bb0a2da713a41d68278f754` | service riotgames |
| `signal` | `svg/signal.svg` | 1671 | unmodified | `437ffbaa9a9f7ac579e40d267e0a55f83e66eefb716b3b4a05a2ab70ce7fd4e7` | service signal |
| `slack` | `svg/slack.svg` | 968 | unmodified | `62e556a75b94516fd8dcfa9c8ee4eae76268b4087ee927d91a5f2d3115d54118` | service slack |
| `snapchat` | `svg/snapchat.svg` | 4625 | unmodified | `0e5fabffd2827f6b2684c743559b93cd454dae51594054fb3b066997a4038763` | service snapchat |
| `soundcloud` | `svg/soundcloud.svg` | 1300 | svgo | `dac7430c5bec9113da4160133a9c9570e033fc57a6d5b2729da81d28d5fdead6` | service soundcloud |
| `soundcloud-dark` | `svg/soundcloud-dark.svg` | 1292 | svgo | `2791ea30d95eac4e7b51fd97b3ab9479e51a4678bd0486dced4ad6a5d030de63` | `soundcloud` on dark backgrounds |
| `spotify` | `svg/spotify.svg` | 1193 | svgo | `e4e5b9605c888c7762a5d94b71f8737f04fcb49ce2aa160445027b68afbea148` | service spotify |
| `steam` | `svg/steam.svg` | 1488 | svgo | `308dea604c3bc03233a93da848d01cd7bf43ad29ab429ed59cd719c7337eea9c` | service steam |
| `surfshark` | `svg/surfshark.svg` | 1589 | svgo | `fb51103261d51322f7a9125e4c6f4c5bf95d62f75ef5abe53bd3ba0dcd356358` | service surfshark |
| `telegram` | `svg/telegram.svg` | 1007 | unmodified | `29edf9cfe2d4c80eb0acd087312eaabba8f7b4c14a4651ccaab51c35b3bb608c` | service telegram |
| `threads` | `svg/threads.svg` | 1143 | unmodified | `619c277e7e5487bb45c22e6d4563fed6478db45ffe35b524d01d740e45de1f3f` | service threads |
| `threads-light` | `svg/threads-light.svg` | 1158 | unmodified | `972d6a443b27333621cb8a12adae6f3cda81a3c22aeebe52422302e0af254065` | `threads` on dark backgrounds |
| `tidal` | `svg/tidal.svg` | 1396 | svgo | `ebed3b1e5a68f2a4c6aae00c9a5a121fabd035fd607b755c1a59dc6791c6d601` | service tidal |
| `tidal-dark` | `svg/tidal-dark.svg` | 1384 | svgo | `fafbcf38e1c58c15df389e4854415cecf0e02ac1fcc9718d3bd5e45ec6c9d9d4` | `tidal` on dark backgrounds |
| `tiktok` | `svg/tiktok.svg` | 1366 | unmodified | `919df6a0deca75be9fd4220458cde7debfbb8207b73ba5b48c09a887e6863d7f` | service tiktok |
| `tiktok-light` | `svg/tiktok-light.svg` | 1378 | unmodified | `29c63bafd4358b4140e6c0e74b2ad0e0a131155d0d23ef946d95ba050fba49ef` | `tiktok` on dark backgrounds |
| `tumblr` | `svg/tumblr.svg` | 759 | unmodified | `d7fa114f6d8e9b5cb617e088b2b73e075146d1059dc713f680b5aff8ec44c622` | service tumblr |
| `twitch` | `svg/twitch.svg` | 585 | svgo | `d3a93cf72b2628127680debdf4f839149d6053af91929c85086a02aa2cac5905` | service twitch |
| `valorant-icon` | `svg/valorant-icon.svg` | 847 | svgo | `f9c5fe38f3e74718a16d1a2a74635b3215a8195f8128bdbf194c528887336aca` | service valorant |
| `viber` | `svg/viber.svg` | 2136 | svgo | `a0554883215e347a85602a34405ed4ead781b4c6f45ced9c8223323e08e5820a` | service viber |
| `wechat` | `svg/wechat.svg` | 1315 | svgo | `acc0695564784e115b0ef898ce1f1b67729a246671009260ecc6df5db28b105c` | service wechat |
| `weibo` | `svg/weibo.svg` | 2406 | svgo | `0b48d9a8106c73d685c19a168ce1b875b2f3d8bacc0f164cf6d44caa64fae73f` | service weibo |
| `whatsapp` | `svg/whatsapp.svg` | 2061 | unmodified | `629ff81469c1200a00c3ce70d829ae8faa4872fa4f786dad890d64966695fd42` | service whatsapp |
| `x` | `svg/x.svg` | 231 | unmodified | `eef86bcbbd5cf2b889be343261c64561c7514e19b7c0dc32c937f0c43d477998` | service twitter (X) |
| `x-light` | `svg/x-light.svg` | 246 | unmodified | `380c48a830f28c36efd4bfc1af7e2c01a85d12b9d948c667e31cb414bdbb33e4` | `x` on dark backgrounds |
| `xbox` | `svg/xbox.svg` | 1385 | unmodified | `f12d88f5a0fab740b6dd53081531435c66fe5bdace51a9f4a22ef1aa54e7a539` | service xbox |
| `yandex` | `svg/yandex.svg` | 226 | svgo | `228cf4e435a1f698be3c087d50baf6d46098b45e35ece572201f3de7817c2e69` | safe-search engine yandex |
| `youtube` | `svg/youtube.svg` | 479 | unmodified | `320ae220c53a6126da81aaf6803d8c813837bcaa95f39dcf5f75932335746673` | service and safe-search engine youtube |
| `youtube-music` | `svg/youtube-music.svg` | 338 | unmodified | `3d92bd8506a96b566f1ca995096421072eddef097ac9d50b50eacb72d33d95e4` | service youtubemusic |
| `zoom` | `svg/zoom.svg` | 393 | unmodified | `02a7a0b2028eb5ab7a9259ec0f9e59e8293244691b535aefdeb2b106023f760c` | service zoom |

## Simple Icons

SPDX-License-Identifier: CC0-1.0

| Field | Value |
|---|---|
| Upstream repository | https://github.com/simple-icons/simple-icons |
| Upstream commit | `bdb4f106a53f2468024038146b41b590200caa87` (2026-12-27T00:29:41Z) |
| Fetched | 2027-01-01 |
| License | CC0-1.0 (`LICENSE-simple-icons`, `LICENSE.md` of that commit; SHA-256 `9046848b63a5c92bff14e4accca80bd987e0623b74adf9226ce5198d312b79d5`) |
| Exceptions | The project says that CC0 does not cover each icon: an icon with its own license has a `license` field in `data/simple-icons.json`. None of the icons below has that field at this commit. Check it again when you add one. |
| Modifications | svgo, and the color of the brand from `data/simple-icons.json`. Supercell's color there is white, so the file for light backgrounds is black. |

| Slug | Upstream file | Bytes | Changes | SHA-256 | Used for |
|---|---|---|---|---|---|
| `9gag` | `icons/9gag.svg` | 705 | fill #000000 | `42e761919b021e8681265ceaef8894c2f93abbd8c0f86474a8081556ba566b04` | service 9gag |
| `9gag-light` | `icons/9gag.svg` | 717 | fill #ffffff | `0c1a4ca978710a1e2f23f8f789a41ee3f684d2022c1d25797a9c811fb196e9de` | `9gag` on dark backgrounds |
| `badoo` | `icons/badoo.svg` | 502 | fill #783bf9 | `accfa0c9ee94805f9991960faf0d5fc6b6533c0e16551f0503f3d9622c6dc5d9` | service badoo |
| `battledotnet` | `icons/battledotnet.svg` | 1158 | fill #4381c3 | `36f36663e180cb37f5bec22c6dca1cbc6a7a45c9fc518f5b9f0074aa25e04c59` | service battlenet |
| `bereal` | `icons/bereal.svg` | 1832 | fill #000000 | `3ae8a0d4b418d5e75ed6b64185a33a6e6d64841ce86293e73f113562657eb4c8` | service bereal |
| `bereal-light` | `icons/bereal.svg` | 1844 | fill #ffffff | `fc3f389eb1c39d067f1cc4c110960dff06b68dcd0d136d20a517710b5996bce6` | `bereal` on dark backgrounds |
| `betfair` | `icons/betfair.svg` | 220 | fill #ffb80b | `ede39cba38b22b6ca19b9cfe45327e9673b2b8084735da7dcf5bcc6e319c3a1b` | service betfair |
| `binance` | `icons/binance.svg` | 378 | fill #f0b90b | `e4242e1ea4d99d3fb9b21a2097b175de5ab5e414ac6305113b129b4d16c38cec` | service binance |
| `cnn` | `icons/cnn.svg` | 1207 | fill #cc0000 | `a41e94e071b6fd316d7ab9554ddd67b68fa7a1fc7c10bf347683a976e3457902` | service cnn |
| `coinbase` | `icons/coinbase.svg` | 2101 | fill #0052ff | `08714f7083c23f171d6cc54e9650db0b4a13ea88978663c4f549183d3e68b7d6` | service coinbase |
| `coinbase-light` | `icons/coinbase.svg` | 2101 | fill #ffffff | `b56a01853fd200adcaa332c4cf3553c7592e4f22ddd9edb5375dbdfaec372dac` | `coinbase` on dark backgrounds |
| `dailymotion` | `icons/dailymotion.svg` | 1331 | fill #0a0a0a | `fd1cc74788befe7ca44a17d45821615897b6ed94a9dc4af362e8f556aa0337c1` | service dailymotion |
| `dailymotion-light` | `icons/dailymotion.svg` | 1328 | fill #ffffff | `1bd830bc2730856358ae187a4b5d636c459280803cfda3aad0a23b5cdf72373f` | `dailymotion` on dark backgrounds |
| `fortnite` | `icons/fortnite.svg` | 176 | fill #000000 | `42e1f8fcc0b8e9be16c8607d88cffa63ccf3e6ea78dad09358098ee6a2227a59` | service fortnite |
| `fortnite-light` | `icons/fortnite.svg` | 188 | fill #ffffff | `6d7c7dd6f83480d819b7b27b266f00040eb664209ae40740a919aafe3499a80b` | `fortnite` on dark backgrounds |
| `gogdotcom` | `icons/gogdotcom.svg` | 1572 | fill #86328a | `f6a804d62d93d500647fb2118997717009528a4dd6a2c7277d5d82cc26796d65` | service gog |
| `gogdotcom-light` | `icons/gogdotcom.svg` | 1569 | fill #ffffff | `b18d665bbeb2ce384e354f35ec66058c5ae1bbe747b1d92a6cca4943a1a49cfd` | `gogdotcom` on dark backgrounds |
| `imgur` | `icons/imgur.svg` | 3969 | fill #1bb76e | `76b2e582138af5392e163688ef184498723630d27071ffdb43484530171e4ba2` | service imgur |
| `itchdotio` | `icons/itchdotio.svg` | 1741 | fill #fa5c5c | `9c61810522e88e733a419995c92d8b2499205d8f475cdb0248eec614208b2f14` | service itchio |
| `kakaotalk` | `icons/kakaotalk.svg` | 1366 | fill #ffcd00 | `55675b8055e86612df3d7126dea0cb3b29c870d6d9021ed9650cfde86634d13c` | service kakaotalk |
| `kucoin` | `icons/kucoin.svg` | 561 | fill #01bc8d | `a6345df62efb5261d65c16f2362def71130581bf63e695480979387ddf492505` | service kucoin |
| `line` | `icons/line.svg` | 968 | fill #00c300 | `78699966351008041360b9535780a9a0809fe95dff4cd543cb7bb2afe7d41b14` | service line |
| `mihoyo` | `icons/mihoyo.svg` | 2167 | fill #4ea4dd | `d6d6297c1e4c925184f55ed4fb06a28df148e6d1159f19c156ccc2852a598117` | service hoyoverse (HoYoverse is miHoYo's brand) |
| `odnoklassniki` | `icons/odnoklassniki.svg` | 656 | fill #ee8208 | `b04ea7cc35ccbd091d5ca5d276a3c5bd7fc2c1dcada19017ba953e04fe4df318` | service okru |
| `okcupid` | `icons/okcupid.svg` | 2001 | fill #0500be | `1183600bc01166cee4dd7e7d7e6b43066f4cacc9023618e921413ccce3696d8f` | service okcupid |
| `okcupid-light` | `icons/okcupid.svg` | 1998 | fill #ffffff | `edd116c113316bfceaa1291d5120d6918fbb684069cba124ed3575925252a142` | `okcupid` on dark backgrounds |
| `okx` | `icons/okx.svg` | 1499 | fill #000000 | `117bb5e4425ada04e763555f446f182dd69ca32ebf5e77e7d6fc167867cf5aab` | service okx |
| `okx-light` | `icons/okx.svg` | 1511 | fill #ffffff | `38ceb8e9a0b90ef76b99f5c29724906019f3e89fc944c045209356e1a64546b1` | `okx` on dark backgrounds |
| `pandora` | `icons/pandora.svg` | 238 | fill #224099 | `e5b6505d7e0af2eba7cf1cc603cb3cf6543a962def3d836d2d289b63eaae938c` | service pandora |
| `pandora-light` | `icons/pandora.svg` | 235 | fill #ffffff | `bfb561910fc295a69d7bb22d026c4d36294f97916740caa8c17824627ed1900f` | `pandora` on dark backgrounds |
| `pixabay` | `icons/pixabay.svg` | 598 | fill #191b26 | `a2116faa5e521773ed91ab561e737744643813cf411b61cc0805abcbe57cec70` | safe-search engine pixabay |
| `pixabay-light` | `icons/pixabay.svg` | 595 | fill #ffffff | `1b29de0927177cf5884d18ee42ae207bf7311e97676f5522bdbd3fd56b49b777` | `pixabay` on dark backgrounds |
| `pubg` | `icons/pubg.svg` | 3762 | fill #f4b942 | `b11fd2a08b1b7cee452ecc62ee077b8063e48744daf5532787e3fa9edbff99b3` | service pubg |
| `quad9` | `icons/quad9.svg` | 418 | fill #dc205e | `7bab84d440975e87cf18992eb7096fca0ae2abe8b997d364fc34c01a7f6a0e76` | upstream provider Quad9 |
| `quora` | `icons/quora.svg` | 314 | fill #b92b27 | `b75875abd6eab0a32d176ef92c52bc8ed1b85af19331f25ce70ef9d1fb0f9c51` | service quora |
| `rockstargames` | `icons/rockstargames.svg` | 767 | fill #fcaf17 | `0bb6b2aff58eb20789449b0b29b9926bbfd9912373fbe21c06e26d2a09651b6d` | service rockstar |
| `stackexchange` | `icons/stackexchange.svg` | 388 | fill #1e5397 | `ce8c95f0f8db4c085f2d18af563698ccda4c38227169da8ea6f97b7873ff218c` | service stackexchange |
| `stackexchange-light` | `icons/stackexchange.svg` | 385 | fill #ffffff | `1f6b895701baacb0a88ccdbffd9e1bf4f95ff3386d80c72881e845f449ac83bc` | `stackexchange` on dark backgrounds |
| `supercell` | `icons/supercell.svg` | 1259 | fill #000000 | `e813207fd2779585ca36e96ba6f3264e532a212db7e959bebf90d824f6c895d7` | service supercell |
| `supercell-light` | `icons/supercell.svg` | 1271 | fill #ffffff | `53cfa72232f611d8110346e91da89d6934b4bdef60d19c75ccc1a91486e17fd9` | `supercell` on dark backgrounds |
| `theguardian` | `icons/theguardian.svg` | 2966 | fill #052962 | `a62996b9fb6df98ae926bb3b0d16cfa6f20dd516a45906c45198e2c7990eb6f7` | service theguardian |
| `theguardian-light` | `icons/theguardian.svg` | 2963 | fill #ffffff | `eecb58d87c81c4981a782dd381073574decadf68f8d087b8dc66148a7fa33ba6` | `theguardian` on dark backgrounds |
| `tinder` | `icons/tinder.svg` | 508 | fill #ff6b6b | `6e26b75becba65e05dc91e7afcac3b2a98a174221dfa2378e1e7187fe8ec07ff` | service tinder |
| `tubi` | `icons/tubi.svg` | 859 | fill #7408ff | `1c898beb7899ff6e385940b00a0e15ac423abf819cc7d01f26c1fc711aa267e2` | service tubi |
| `tubi-light` | `icons/tubi.svg` | 859 | fill #ffffff | `b0182e92be4cf1a88f77e0ad7fd2eefe9112ae51ce2f426116b2ee99f3d43682` | `tubi` on dark backgrounds |
| `ubisoft` | `icons/ubisoft.svg` | 994 | fill #000000 | `0517d29b6d3fe1937822bb6a9882bc1869ca81c0ad919db786a16eb200c03816` | service ubisoft |
| `ubisoft-light` | `icons/ubisoft.svg` | 1006 | fill #ffffff | `1b91dc867ae4c94616ddae722a442d297c9fd035295e082c570b5162026ecb1a` | `ubisoft` on dark backgrounds |
| `vimeo` | `icons/vimeo.svg` | 578 | fill #1ab7ea | `aa2493a0cb45e22ac15290cde5eef58fdbd4c998078d1145d49f84648b053474` | service vimeo |
| `vk` | `icons/vk.svg` | 1245 | fill #0077ff | `f930c58d3145282fe83c904e76a18ab0c7b5f7508dc919c02ca0629d384a9805` | service vk |
| `wetransfer` | `icons/wetransfer.svg` | 882 | fill #409fff | `7f6459eafeec505fa100747b63a3480c1c2c78ef507faf915841cb9af0476913` | service wetransfer |

## Lobe Icons

SPDX-License-Identifier: MIT

| Field | Value |
|---|---|
| Upstream repository | https://github.com/lobehub/lobe-icons |
| Upstream commit | `c71762f85b4eb965f369de91a1063cd5cebbd623` (2026-12-11T16:55:32Z) |
| Fetched | 2027-01-01 |
| License | MIT, Copyright (c) 2023 LobeHub (`LICENSE-lobe-icons`, `LICENSE` of that commit; SHA-256 `add9d7531d1b21646317a8958e38fc727506fa39d24bdecb44154d943c82753a`) |
| Modifications | svgo, and black or white in place of `currentColor` |

| Slug | Upstream file | Bytes | Changes | SHA-256 | Used for |
|---|---|---|---|---|---|
| `elevenlabs` | `packages/static-svg/icons/elevenlabs.svg` | 180 | svgo, fill #000000 | `b6af556ea4191e41a128bed153d78806e987748d7d47c6c73ccfffb5f90531a8` | service elevenlabs |
| `elevenlabs-light` | `packages/static-svg/icons/elevenlabs.svg` | 192 | svgo, fill #ffffff | `06752453ae1790672406280a7d827daf7b303d5e58e7b9e91d11237c3b5575eb` | `elevenlabs` on dark backgrounds |
| `huggingface` | `packages/static-svg/icons/huggingface-color.svg` | 3615 | svgo | `7f0ce5f89c0d5b4454de4159eef3b92e19b1a4a9212b52e31db6c7ab732fb21b` | service huggingface |
| `inflection` | `packages/static-svg/icons/inflection.svg` | 568 | svgo, fill #000000 | `f94f4fa51ad3b435f35fc23179a76825d93fc1032bfb7f16bb7dd004144dca3e` | service pi (Pi is made by Inflection AI; its company logo stands for it) |
| `inflection-light` | `packages/static-svg/icons/inflection.svg` | 580 | svgo, fill #ffffff | `fd1bd0000c2639aec80623a10c91f76d112cf9ac55e6e37f606c5a63f730369b` | `inflection` on dark backgrounds |
| `midjourney` | `packages/static-svg/icons/midjourney.svg` | 3675 | svgo, fill #000000 | `d73014c54b57b518ec7919a505bee94c2abe5b0b5497020f39d7e238f89b8912` | service midjourney |
| `midjourney-light` | `packages/static-svg/icons/midjourney.svg` | 3687 | svgo, fill #ffffff | `8fd14ef5ebe51eadcb84fc38f8c849696fa0e7c9abad9f6144acb064c28da5ee` | `midjourney` on dark backgrounds |
| `poe` | `packages/static-svg/icons/poe-color.svg` | 1984 | svgo, fill #000000 | `6cf8323811cd372765efe0b1e06c200a464748afa679f874abf6dda9c2eaf92a` | service poe |
| `poe-light` | `packages/static-svg/icons/poe-color.svg` | 1996 | svgo, fill #ffffff | `4887567676f72a24330e588880383a19989d22dd483a517ae0f1f3fab524fc42` | `poe` on dark backgrounds |
| `replicate` | `packages/static-svg/icons/replicate.svg` | 253 | svgo, fill #000000 | `441b915fa5c067101aa2df912700055f2be93d7ea0fac40f3c3e95dcc7cd3a24` | service replicate |
| `replicate-light` | `packages/static-svg/icons/replicate.svg` | 265 | svgo, fill #ffffff | `a2c9c6682ccc80f9b63f67cd7693e346ca5c60a1d6d49d02e4d56498e59bd09d` | `replicate` on dark backgrounds |
| `runway` | `packages/static-svg/icons/runway.svg` | 681 | svgo, fill #000000 | `ac1aa62710bcd0cb66ccb44c385f098b20428eace775cbdf3ececc6803ca7463` | service runway |
| `runway-light` | `packages/static-svg/icons/runway.svg` | 693 | svgo, fill #ffffff | `2adf94bcce5dc4aceb8b6010df99e903d28523d8b15517c778cbca6fae5f32cb` | `runway` on dark backgrounds |
| `stability` | `packages/static-svg/icons/stability-color.svg` | 872 | svgo | `dd7d21e9b1ce14a6b3475c319f844156374b19c1abfa7862ab0a400fc15c922a` | service stability |
| `suno` | `packages/static-svg/icons/suno.svg` | 247 | svgo, fill #000000 | `7c33757fcd05578bdd6474595f3cb57a4259c18272d8f167d48de517974b0817` | service suno |
| `suno-light` | `packages/static-svg/icons/suno.svg` | 259 | svgo, fill #ffffff | `c61f89f7e4a7db1bf495a09e682f9aacf2b170c68fffeece64ad19c720ce649b` | `suno` on dark backgrounds |

## selfh.st Icons

SPDX-License-Identifier: CC-BY-4.0

| Field | Value |
|---|---|
| Upstream repository | https://github.com/selfhst/icons |
| Upstream commit | `c36718042801090da679aa82777a72e4eb961ab5` (2026-12-31T11:48:42Z) |
| Fetched | 2027-01-01 |
| License | [CC-BY-4.0](https://creativecommons.org/licenses/by/4.0/) (`LICENSE-selfhst-icons`, `LICENSE` of that commit; SHA-256 `7e7170e3cebf88a9f60c7b8421418323c09304da1af4d5e90f4da1dc1c8a2661`) |
| Credit | "selfh.st Icons" by selfh.st, https://selfh.st/icons/, licensed under CC BY 4.0 |
| Modifications | svgo |

| Slug | Upstream file | Bytes | Changes | SHA-256 | Used for |
|---|---|---|---|---|---|
| `etsy` | `svg/etsy.svg` | 711 | svgo | `42890c02bbba9c98d2bb92c6a565f822e9e409428ad3b75bfe5deac1fd659154` | service etsy |
| `minecraft` | `svg/minecraft.svg` | 6956 | svgo | `3c489d4d5aa6084730218af321e2554d5051dbd3bd4df9d4a55af579a9748026` | service minecraft |
| `opendns` | `svg/opendns.svg` | 694 | svgo | `60d44c4e9f98c458746fd258999032dcfda69dec07202118f6fabaefcc45eaf4` | upstream provider OpenDNS |
| `roblox` | `svg/roblox.svg` | 363 | svgo | `b5e89c62444cb433e306e6ebaac65a1ddc7f1b12cb43800ef21278d80704cd74` | service roblox |
| `temu` | `svg/temu.svg` | 2560 | svgo | `24e42898923e8848e23e0d3cee9e0a8b0fe9b63095d073ddef83c4f751953c50` | service temu |
| `the-new-york-times` | `svg/the-new-york-times.svg` | 935 | svgo | `205f8b3d75d5a2e97679596f017fbdefc94169ca6b717830b855f63956e6b477` | service nytimes |
| `the-new-york-times-light` | `svg/the-new-york-times-light.svg` | 953 | svgo | `73afc447a5b6820ad2a92964cdcc0ce825d6bb96445cb5c029ab00e09e44d9d0` | `the-new-york-times` on dark backgrounds |
| `tor` | `svg/tor.svg` | 3197 | svgo | `c9ce19a617af999c966a2736a8af76e5de5eee91bea3e848426441eef154b4d0` | service torproject |
| `walmart` | `svg/walmart.svg` | 923 | svgo | `61a64608c93a3c0a77a7bee26cd3727bfe828554b499fdd34e1f689ef50b1e3d` | service walmart |

## Updating

Clone the project at a newer commit and copy the files that you want into an
empty directory. Run svgo with the options above, copy the results here, and
write the rows (slug, upstream file, bytes, changes, SHA-256) and the commit.
`TestIconProvenance` fails when a file has no row, its SHA-256 differs or its
section has no license text here. `TestIconsSafe` fails when a file carries a
script, an event handler, a `foreignObject`, an entity declaration or a
reference outside the document. Name a new icon in `catalogue.json` with `icon`.
