// Content categories: topic lists of two publishers, offered as well-known
// lists in the list wizard and as categories a policy turns on. Nothing is
// embedded: a category is a BlockList "<publisher>-<id>" ("hagezi-gambling",
// "blp-gambling") with the upstream URL as its one source, created on demand
// in the policy's namespace and refreshed on the normal list schedule
// (blocking.refreshInterval). kudurru only names the URLs; each instance
// downloads the lists itself.
//
// HaGeZi (https://github.com/hagezi/dns-blocklists, GPL-3.0): the files
// under adblock/, updated daily. Checked on 2027-01-01: kudurru reads every
// rule of them.
//
// The Block List Project (https://github.com/blocklistproject/Lists),
// checked at commit ee3bdbaddf49c756cf3340bb2e6a9dee5282d1c6 (main,
// 2026-07-20): the repository's LICENSE is the Unlicense (public domain);
// the list files' headers say "License: MIT"; several lists merge
// third-party upstream lists (config/lists.yml), the gambling and porn lists
// among them HaGeZi's (GPL-3.0). The files are the "No IP" (one domain per
// line) variants under alt-version/. The repository is archived: the files
// still download, but nobody updates them since July 2026.
import { ApiError } from '../api/client';
import type { AnyObject, BlockList } from '../api/types';

export type ContentPublisher = 'hagezi' | 'blp';

export interface ContentPublisherInfo {
  id: ContentPublisher;
  name: string;
  repo: string;
  /** What a person choosing between the publishers needs to know. */
  note: string;
  /** False when the publisher no longer updates its lists. */
  isMaintained: boolean;
}

/** In the order the dashboard offers them. */
export const CONTENT_PUBLISHERS: ContentPublisherInfo[] = [
  {
    id: 'hagezi',
    name: 'HaGeZi',
    repo: 'https://github.com/hagezi/dns-blocklists',
    note: 'Updated daily. Published under GPL-3.0. kudurru does not ship these lists: this server downloads them.',
    isMaintained: true,
  },
  {
    id: 'blp',
    name: 'Block List Project',
    repo: 'https://github.com/blocklistproject/Lists',
    note: 'Not updated since July 2026: the project is archived. The lists still work, but new sites are missing. Published under the Unlicense (public domain); some lists merge third-party lists, the gambling and adult ones among them HaGeZi’s (GPL-3.0). kudurru does not ship them: this server downloads them.',
    isMaintained: false,
  },
];

export function contentPublisher(id: ContentPublisher): ContentPublisherInfo {
  return CONTENT_PUBLISHERS.find((p) => p.id === id) as ContentPublisherInfo;
}

export type ContentGroup = 'content' | 'security' | 'bypass' | 'privacy';

export const CONTENT_GROUPS: { id: ContentGroup; name: string }[] = [
  { id: 'content', name: 'Content' },
  { id: 'security', name: 'Security' },
  { id: 'bypass', name: 'Ways around this DNS server' },
  { id: 'privacy', name: 'Ads and tracking' },
];

export interface ContentCategory {
  publisher: ContentPublisher;
  /** Stable ID within the publisher; the BlockList is "<publisher>-<id>". */
  id: string;
  name: string;
  group: ContentGroup;
  description: string;
  /** The upstream file name without "-nl.txt" (Block List Project) or ".txt" (HaGeZi). */
  file: string;
  /** Rough size when it was checked, for the choice. */
  size: string;
  /** Upstream lists it merges, when the project's config names any. */
  merges?: string;
}

export const CONTENT_CATEGORIES: ContentCategory[] = [
  { publisher: 'hagezi', id: 'gambling', name: 'Gambling', group: 'content', description: 'Betting, casino and lottery sites.', file: 'gambling', size: '~760k names' },
  { publisher: 'hagezi', id: 'gambling-medium', name: 'Gambling (medium)', group: 'content', description: 'The most used gambling sites. Needs less memory than the full list.', file: 'gambling.medium', size: '~115k names' },
  { publisher: 'hagezi', id: 'nsfw', name: 'Adult content', group: 'content', description: 'Pornography and other adult sites.', file: 'nsfw', size: '~310k names' },
  { publisher: 'hagezi', id: 'anti-piracy', name: 'Piracy and torrents', group: 'content', description: 'Illegal streaming, download and torrent sites.', file: 'anti.piracy', size: '~66k names' },
  { publisher: 'hagezi', id: 'social', name: 'Social networks', group: 'content', description: 'Social networks and the names that their apps use.', file: 'social', size: '~8k names' },
  { publisher: 'hagezi', id: 'nosafesearch', name: 'Search without safe search', group: 'content', description: 'Search engines that have no safe search. Use it together with Safe search.', file: 'nosafesearch', size: '~100 names' },
  { publisher: 'hagezi', id: 'tif', name: 'Threat Intelligence Feeds', group: 'security', description: 'Malware, phishing, scam and command-and-control names from public threat feeds. Very large: it needs several hundred MB of memory.', file: 'tif', size: '~1M names' },
  { publisher: 'hagezi', id: 'tif-medium', name: 'Threat Intelligence Feeds (medium)', group: 'security', description: 'The most important names of the threat feeds. Needs less memory than the full list.', file: 'tif.medium', size: '~260k names' },
  { publisher: 'hagezi', id: 'fake', name: 'Scams and fake sites', group: 'security', description: 'Fake shops, scams, and sites that imitate others.', file: 'fake', size: '~10k names' },
  { publisher: 'hagezi', id: 'popupads', name: 'Pop-up ads', group: 'security', description: 'Annoying and malicious pop-ups.', file: 'popupads', size: '~75k names' },
  { publisher: 'hagezi', id: 'hoster', name: 'Badware hosters', group: 'security', description: 'Free hosting services that are often used for malware and phishing. It can block harmless sites there.', file: 'hoster', size: '~1.4k names' },
  { publisher: 'hagezi', id: 'dyndns', name: 'Dynamic DNS', group: 'security', description: 'Dynamic DNS services that malware often uses. It also blocks home servers with such a name.', file: 'dyndns', size: '~1.9k names' },
  { publisher: 'hagezi', id: 'urlshortener', name: 'URL shorteners', group: 'security', description: 'Link shorteners, which hide the destination. It also breaks harmless short links.', file: 'urlshortener', size: '~9k names' },
  { publisher: 'hagezi', id: 'spam-tlds', name: 'Most abused top-level domains', group: 'security', description: 'Complete top-level domains that are mostly used for spam and abuse. It also blocks harmless sites there.', file: 'spam-tlds-adblock', size: '~130 names' },
  { publisher: 'hagezi', id: 'doh-vpn-proxy-bypass', name: 'Encrypted DNS, VPN, Tor and proxies', group: 'bypass', description: 'Servers of encrypted DNS, VPN, Tor and proxy services, which people use to get around this DNS server.', file: 'doh-vpn-proxy-bypass', size: '~15k names' },
  { publisher: 'hagezi', id: 'doh', name: 'Encrypted DNS only', group: 'bypass', description: 'Only the servers of encrypted DNS. VPN services keep working.', file: 'doh', size: '~3.6k names' },
  { publisher: 'hagezi', id: 'native-amazon', name: 'Amazon trackers', group: 'privacy', description: 'Built-in trackers of Amazon devices, such as Fire TV and Echo.', file: 'native.amazon', size: '~370 names' },
  { publisher: 'hagezi', id: 'native-apple', name: 'Apple trackers', group: 'privacy', description: 'Built-in trackers of Apple devices.', file: 'native.apple', size: '~100 names' },
  { publisher: 'hagezi', id: 'native-huawei', name: 'Huawei trackers', group: 'privacy', description: 'Built-in trackers of Huawei devices.', file: 'native.huawei', size: '~150 names' },
  { publisher: 'hagezi', id: 'native-lgwebos', name: 'LG webOS trackers', group: 'privacy', description: 'Built-in trackers of LG TVs.', file: 'native.lgwebos', size: '~460 names' },
  { publisher: 'hagezi', id: 'native-oppo-realme', name: 'OPPO and realme trackers', group: 'privacy', description: 'Built-in trackers of OPPO and realme phones.', file: 'native.oppo-realme', size: '~510 names' },
  { publisher: 'hagezi', id: 'native-roku', name: 'Roku trackers', group: 'privacy', description: 'Built-in trackers of Roku devices and TVs.', file: 'native.roku', size: '~50 names' },
  { publisher: 'hagezi', id: 'native-samsung', name: 'Samsung trackers', group: 'privacy', description: 'Built-in trackers of Samsung devices and TVs.', file: 'native.samsung', size: '~190 names' },
  { publisher: 'hagezi', id: 'native-tiktok', name: 'TikTok trackers', group: 'privacy', description: 'Built-in trackers of the TikTok app.', file: 'native.tiktok', size: '~540 names' },
  { publisher: 'hagezi', id: 'native-vivo', name: 'Vivo trackers', group: 'privacy', description: 'Built-in trackers of Vivo phones.', file: 'native.vivo', size: '~300 names' },
  { publisher: 'hagezi', id: 'native-winoffice', name: 'Windows and Office trackers', group: 'privacy', description: 'Built-in trackers of Windows and Microsoft Office.', file: 'native.winoffice', size: '~400 names' },
  { publisher: 'hagezi', id: 'native-xiaomi', name: 'Xiaomi trackers', group: 'privacy', description: 'Built-in trackers of Xiaomi devices.', file: 'native.xiaomi', size: '~370 names' },
  { publisher: 'blp', id: 'gambling', name: 'Gambling', group: 'content', description: 'Betting, casino and lottery sites.', file: 'gambling', size: '~280k names', merges: 'HaGeZi gambling (GPL-3.0), ShadowWhisperer' },
  { publisher: 'blp', id: 'porn', name: 'Adult content', group: 'content', description: 'Pornography and other adult sites.', file: 'porn', size: '~950k names', merges: 'HaGeZi NSFW (GPL-3.0), ShadowWhisperer, zachlagden' },
  { publisher: 'blp', id: 'drugs', name: 'Drugs', group: 'content', description: 'Sites selling or promoting illegal drugs.', file: 'drugs', size: '~26k names' },
  { publisher: 'blp', id: 'vaping', name: 'Vaping', group: 'content', description: 'Vape and e-cigarette shops.', file: 'vaping', size: '~120 names' },
  { publisher: 'blp', id: 'piracy', name: 'Piracy', group: 'content', description: 'Illegal streaming and download sites.', file: 'piracy', size: '~2k names' },
  { publisher: 'blp', id: 'torrent', name: 'Torrent sites', group: 'content', description: 'Torrent indexes and trackers.', file: 'torrent', size: '~2.6k names' },
  { publisher: 'blp', id: 'malware', name: 'Malware', group: 'security', description: 'Hosts that distribute malware. Very large: about 2.6 million names, so it needs several hundred MB of memory.', file: 'malware', size: '~2.6M names', merges: 'ShadowWhisperer, zachlagden' },
  { publisher: 'blp', id: 'phishing', name: 'Phishing', group: 'security', description: 'Sites that imitate others to steal credentials.', file: 'phishing', size: '~190k names' },
  { publisher: 'blp', id: 'scam', name: 'Scams', group: 'security', description: 'Scam shops and fake services.', file: 'scam', size: '~8.5k names', merges: 'ShadowWhisperer' },
  { publisher: 'blp', id: 'fraud', name: 'Fraud', group: 'security', description: 'Fraudulent sites.', file: 'fraud', size: '~285k names', merges: 'zachlagden' },
  { publisher: 'blp', id: 'ransomware', name: 'Ransomware', group: 'security', description: 'Ransomware command-and-control and distribution hosts.', file: 'ransomware', size: '~1.9k names' },
  { publisher: 'blp', id: 'crypto', name: 'Cryptojacking', group: 'security', description: 'In-browser crypto miners and crypto scams.', file: 'crypto', size: '~1.3k names', merges: 'ShadowWhisperer' },
  { publisher: 'blp', id: 'redirect', name: 'Malicious redirects', group: 'security', description: 'URL shorteners and redirectors used to hide destinations.', file: 'redirect', size: '~110k names' },
  { publisher: 'blp', id: 'ads', name: 'Ads', group: 'privacy', description: 'Ad servers.', file: 'ads', size: '~235k names', merges: 'ShadowWhisperer, zachlagden' },
  { publisher: 'blp', id: 'tracking', name: 'Tracking', group: 'privacy', description: 'Tracking and analytics hosts.', file: 'tracking', size: '~145k names', merges: 'ShadowWhisperer, zachlagden' },
  { publisher: 'blp', id: 'smart-tv', name: 'Smart TV telemetry', group: 'privacy', description: 'Telemetry of smart TVs (a beta list).', file: 'smart-tv', size: '~90 names' },
];

/** The list URL of a category (the publisher's own hosting on GitHub). */
export function contentURL(c: ContentCategory): string {
  return c.publisher === 'hagezi'
    ? `https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/${c.file}.txt`
    : `https://blocklistproject.github.io/Lists/alt-version/${c.file}-nl.txt`;
}

/** HaGeZi's files are adblock rules, the Block List Project's one domain per line. */
export function contentFormat(c: ContentCategory): 'adblock' | 'domains' {
  return c.publisher === 'hagezi' ? 'adblock' : 'domains';
}

export function contentLicense(c: ContentCategory): string {
  if (c.publisher === 'hagezi') return 'GPL-3.0';
  return c.merges?.includes('GPL') ? 'Unlicense, merges GPL-3.0' : 'Unlicense';
}

export function contentListName(c: Pick<ContentCategory, 'publisher' | 'id'>): string {
  return `${c.publisher}-${c.id}`;
}

/** "Gambling (HaGeZi)": both publishers have some of the topics. */
export function contentLabel(c: ContentCategory): string {
  return `${c.name} (${contentPublisher(c.publisher).name})`;
}

export function contentCategoryOfList(name: string): ContentCategory | undefined {
  return CONTENT_CATEGORIES.find((c) => contentListName(c) === name);
}

/** The BlockList a content category is (what ensureContentLists creates). */
export function contentList(c: ContentCategory, namespace: string): BlockList {
  const publisher = contentPublisher(c.publisher);
  return {
    apiVersion: 'kudurru.io/v1alpha1',
    kind: 'BlockList',
    metadata: {
      name: contentListName(c),
      namespace,
      annotations: { 'kudurru.io/comment': `Content category ${c.name}: ${publisher.name} (${publisher.repo}), downloaded from its URL` },
    },
    spec: { mode: 'block', sources: [{ name: c.publisher === 'hagezi' ? 'hagezi' : 'blocklistproject', url: contentURL(c), format: contentFormat(c) }] },
  };
}

/** The content categories refs names whose BlockList does not exist yet in namespace. */
export function missingContentLists(refs: string[], existing: AnyObject[], namespace: string): ContentCategory[] {
  const have = new Set(existing.filter((o) => (o.metadata.namespace ?? 'default') === namespace).map((o) => o.metadata.name));
  return refs.map(contentCategoryOfList).filter((c): c is ContentCategory => !!c && !have.has(contentListName(c)));
}

interface ListApi {
  objects: {
    list: (kind: 'blocklists') => Promise<{ items: AnyObject[] }>;
    create: (kind: 'blocklists', obj: BlockList) => Promise<unknown>;
  };
}

/**
 * Creates the BlockLists of the content categories refs names that do not
 * exist yet in namespace; returns the names it created. Call it before
 * writing a policy whose blockListRefs may name new ones.
 */
export async function ensureContentLists(api: ListApi, namespace: string, refs: string[] | undefined): Promise<string[]> {
  if (!refs?.some((r) => contentCategoryOfList(r))) return [];
  const existing = (await api.objects.list('blocklists')).items;
  const created: string[] = [];
  for (const c of missingContentLists(refs, existing, namespace)) {
    try {
      await api.objects.create('blocklists', contentList(c, namespace));
      created.push(contentListName(c));
    } catch (err) {
      // Another tab or policy created it meanwhile: use that one.
      if (!(err instanceof ApiError && err.status === 409)) throw err;
    }
  }
  return created;
}
