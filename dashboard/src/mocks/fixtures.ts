// Realistic fixtures for MSW (development with `bun run dev:mock` and the
// tests): 3 zones with 50 records, 8 block/allow lists including the
// starter list, 4 client groups, 5 policies, 24 h of time series, 500
// query-log rows and 2 nodes. Everything is generated from a fixed seed
// relative to a fixed clock (`now`), so tests see the same data each run.
import type {
  AnyObject,
  ApiToken,
  AuditEvent,
  BlockList,
  ClientGroup,
  DNSRecordSet,
  DNSZone,
  DiagnosisMessage,
  Endpoint,
  NodeInfo,
  Policy,
  QueryRow,
  SettingKey,
  RPZFeed,
  SecondaryRuntime,
  StubRuntime,
  TimeseriesPoint,
} from '../api/types';
import schemaJSON from './data/settings-schema.json';
import { pick, pickSkewed, rng } from './rand';
import type { EdgeBlock, LicenseInfo, QuerylogSink, RoleBindingDesired, UnblockRequest } from '../api/types';

const NS = 'default';
const API = 'kudurru.io/v1alpha1' as const;
const MANAGED = 'kudurru.io/managed-by';

export interface MockUser {
  username: string;
  password: string;
  name: string;
  roles: string[];
  mustChangePassword?: boolean;
  /** IAM inventory fields (mocks/iam.ts); fixture accounts derive them. */
  uid?: string;
  resourceVersion?: string;
  disabled?: boolean;
  groups?: string[];
  /** 'api' (the default) or another manager, which the writers refuse. */
  managedBy?: string;
  /** null: never signed in. */
  lastLoginAt?: string | null;
}

export interface MockDB {
  now: number;
  zones: DNSZone[];
  /** Node-local receiver state, deliberately separate from DNSZone status. */
  secondaryRuntime: Record<string, SecondaryRuntime>;
  stubRuntime: Record<string, StubRuntime>;
  /** This node's RPZ feeds (GET /blocklists/_rpz, D391); node-local like secondaryRuntime. false: no feed manager (501). */
  rpzFeeds: RPZFeed[] | false;
  recordSets: DNSRecordSet[];
  lists: BlockList[];
  groups: ClientGroup[];
  policies: Policy[];
  queries: QueryRow[];
  series: TimeseriesPoint[];
  nodes: NodeInfo[];
  messages: DiagnosisMessage[];
  audit: AuditEvent[];
  /** The `settings` documents of GET /settings (cluster) and GET /node/config (node). */
  settings: Record<string, unknown>;
  nodeConfig: Record<string, unknown>;
  /** PATCH /settings answers persisted:false when there is no settings file. */
  settingsPersisted: boolean;
  /** Set to an owner to answer PATCH /settings with 409 managed_by (Kubernetes). */
  settingsManagedBy?: string;
  settingsOwner?: 'gitops' | 'ui';
  settingsRevision?: number;
  settingsConflict?: boolean;
  schema: SettingKey[];
  blocking: { blocking: boolean; until?: number };
  /** blocking.enabled; false makes GET /dns/blocking answer configured:false. */
  blockingConfigured?: boolean;
  tokens: ApiToken[];
  users: MockUser[];
  session: { user: MockUser } | null;
  nextQueryID: number;
  rv: number;
  /** Unblock requests from the block page, newest first. */
  unblock: UnblockRequest[];
  /** GET /license (nodesInUse follows `nodes`, devicesInUse the devices of mocks/devices.ts); the default is a personal key with every feature. */
  license: LicenseInfo;
  /** Active operator edge blocks (GET /edge/blocks, D388) and the revision of the set. */
  edgeBlocks: EdgeBlock[];
  edgeBlockRevision: number;
  /** GET /querylog/sinks of the answering node (D371). */
  querylogSinks: QuerylogSink[];
  /** RoleBindings created through POST /iam/rolebindings. */
  createdRoleBindings: RoleBindingDesired[];
  /** GET /auth/status capabilities (D387, D396); the complete SQLite runtime offers all of them. */
  authCapabilities: { factorManagement: boolean; localUserCommands: boolean; iamObjectCommands?: boolean };
}

/** Every licensed feature (internal/license Features). */
export const ALL_FEATURES = ['oidc', 'edge', 'integrations', 'rbac', 'audit', 'longterm', 'requests', 'devices'];

/** A node without a key: one node, one policy (the seeded default), no licensed feature. */
export function communityLicense(): LicenseInfo {
  return { state: 'community', nodes: 1, nodesInUse: 1, defaultNamespace: 'default', overLimit: false, devices: 0, devicesInUse: 0, devicesOverLimit: false, features: [], policyLimit: 1, took_ms: 0 };
}

export const CLIENTS: { ip: string; name: string; group: string }[] = [
  { ip: '192.168.1.10', name: 'robert-laptop', group: 'default' },
  { ip: '192.168.1.11', name: 'robert-phone', group: 'default' },
  { ip: '192.168.1.20', name: 'living-room-tv', group: 'iot' },
  { ip: '192.168.1.21', name: 'thermostat', group: 'iot' },
  { ip: '192.168.1.22', name: 'doorbell', group: 'iot' },
  { ip: '192.168.1.30', name: 'kids-tablet', group: 'kids' },
  { ip: '192.168.1.31', name: 'kids-laptop', group: 'kids' },
  { ip: '192.168.1.40', name: 'nas', group: 'servers' },
  { ip: '192.168.1.41', name: 'homeassistant', group: 'servers' },
  { ip: '192.168.1.50', name: 'guest-phone', group: 'default' },
  { ip: '10.0.0.5', name: 'k8s-node-a', group: 'servers' },
  { ip: '2001:db8::1:10', name: 'robert-laptop-v6', group: 'default' },
];

const PERMITTED_DOMAINS = [
  'www.google.com', 'connectivitycheck.gstatic.com', 'api.github.com', 'github.com', 'objects.githubusercontent.com',
  'time.apple.com', 'gateway.icloud.com', 'www.wikipedia.org', 'en.wikipedia.org', 'proxy.golang.org',
  'registry.npmjs.org', 'www.youtube.com', 'i.ytimg.com', 'netflix.com', 'nflxvideo.net', 'pool.ntp.org',
  'discord.com', 'cdn.discordapp.com', 'slack.com', 'zoom.us', 'outlook.office365.com', 'login.microsoftonline.com',
  'api.spotify.com', 'open.spotify.com', 'news.ycombinator.com', 'www.reddit.com', 'cloudflare-dns.com',
  'updates.home-assistant.io', 'firmware.ring.com', 'ota.nest.com', 'store.steampowered.com', 'raw.githubusercontent.com',
];
const BLOCKED_DOMAINS: { domain: string; list: string; rule: string; status: string }[] = [
  { domain: 'doubleclick.net', list: 'default/stevenblack', rule: '0.0.0.0 doubleclick.net', status: 'blocked_list' },
  { domain: 'ads.google.com', list: 'default/starter', rule: 'ads.google.com', status: 'blocked_list' },
  { domain: 'googleadservices.com', list: 'default/stevenblack', rule: '0.0.0.0 googleadservices.com', status: 'blocked_list' },
  { domain: 'app-measurement.com', list: 'default/oisd-small', rule: '||app-measurement.com^', status: 'blocked_list' },
  { domain: 'graph.facebook.com', list: 'default/oisd-small', rule: '||graph.facebook.com^', status: 'blocked_list' },
  { domain: 'telemetry.tv-vendor.example', list: 'default/regex-trackers', rule: '/^telemetry\\./', status: 'blocked_regex' },
  { domain: 'metrics.roku.com', list: 'default/regex-trackers', rule: '/^metrics\\./', status: 'blocked_regex' },
  { domain: 'tracking.example-shop.com', list: 'default/ui-deny', rule: 'tracking.example-shop.com', status: 'blocked_exact' },
  { domain: 'cdn.tracker-cname.example', list: 'default/stevenblack', rule: '0.0.0.0 tracker-cname.example', status: 'blocked_cname' },
  { domain: 'stats.g.doubleclick.net', list: 'default/stevenblack', rule: '0.0.0.0 stats.g.doubleclick.net', status: 'blocked_list' },
  { domain: 'tiktokv.com', list: 'default/starter', rule: 'tiktokv.com', status: 'blocked_list' },
];
const LOCAL_NAMES = ['nas.home.arpa', 'homeassistant.home.arpa', 'printer.home.arpa', 'grafana.example.internal', 'git.example.internal'];
/** Upstream labels as the query log writes them: group/server (the display name when set). */
export const UPSTREAMS = ['default/cloudflare', 'default/quad9', 'filtered/https://dns.google/dns-query', 'resolver/recursive'];
const QTYPES = ['A', 'A', 'A', 'AAAA', 'AAAA', 'HTTPS', 'PTR', 'TXT', 'SRV', 'MX'];
const PROTOS = ['udp', 'udp', 'udp', 'tcp', 'dot', 'doh'];

/** The fixed "now" every fixture is relative to: 2026-10-10 18:00 UTC. */
export const FIXED_NOW = Date.UTC(2026, 9, 10, 18, 0, 0);

function meta(name: string, managedBy: string, extra: Partial<AnyObject['metadata']> = {}, namespaced = true) {
  return {
    name,
    ...(namespaced ? { namespace: NS } : {}),
    uid: `uid-${name}`,
    resourceVersion: '1',
    generation: 1,
    creationTimestamp: '2026-09-01T12:00:00Z',
    annotations: { [MANAGED]: managedBy, ...(extra.annotations ?? {}) },
    ...(extra.labels ? { labels: extra.labels } : {}),
  };
}

function ready(reason = 'AsExpected', message = '') {
  return [{ type: 'Ready', status: 'True' as const, reason, message, lastTransitionTime: '2026-10-10T06:00:00Z' }];
}

function buildZones(): DNSZone[] {
  return [
    {
      apiVersion: API,
      kind: 'DNSZone',
      metadata: meta('root', 'bootstrap', {}, false),
      spec: { zoneName: '.', type: 'forward', forward: { upstreamGroup: 'default' } },
      status: { serial: 0, recordCount: 0, conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'DNSZone',
      metadata: meta('home-arpa', 'file:objects.d/zones.yaml', {}, false),
      spec: {
        zoneName: 'home.arpa.',
        type: 'primary',
        soa: { mname: 'ns1.home.arpa.', rname: 'hostmaster.home.arpa.', refresh: 3600, retry: 600, expire: 604800, minimum: 300 },
        nameservers: ['ns1.home.arpa.'],
        defaultTTL: 300,
        policy: { zoneTransfer: 'useNetworkACL', transferACL: ['192.168.1.0/24'], notify: 'specified', notifyTargets: ['192.168.1.2:53'] },
      },
      status: { serial: 2026101007, recordCount: 0, contentHash: 'sha256:7f1c', conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'DNSZone',
      metadata: meta('example-internal', 'api', {}, false),
      spec: {
        zoneName: 'example.internal.',
        type: 'primary',
        nameservers: ['ns1.example.internal.', 'ns2.example.internal.'],
        defaultTTL: 600,
        policy: { zoneTransfer: 'deny', notify: 'zoneNameServers' },
      },
      status: { serial: 2026100912, recordCount: 0, contentHash: 'sha256:a03e', conditions: ready() },
    },
  ];
}

function ep(dnsName: string, recordType: string, targets: string[], recordTTL?: number, extra: Partial<Endpoint> = {}): Endpoint {
  return { dnsName, recordType, targets, ...(recordTTL ? { recordTTL } : {}), ...extra };
}

function buildRecordSets(): DNSRecordSet[] {
  const home: Endpoint[] = [
    ep('home.arpa', 'NS', ['ns1.home.arpa.']),
    ep('ns1.home.arpa', 'A', ['192.168.1.2']),
    ep('router.home.arpa', 'A', ['192.168.1.1']),
    ep('nas.home.arpa', 'A', ['192.168.1.40'], 3600, { kudurru: { comment: 'Synology, rack shelf 2' } }),
    ep('nas.home.arpa', 'AAAA', ['2001:db8::40']),
    ep('homeassistant.home.arpa', 'A', ['192.168.1.41']),
    ep('ha.home.arpa', 'CNAME', ['homeassistant.home.arpa.']),
    ep('printer.home.arpa', 'A', ['192.168.1.60']),
    ep('tv.home.arpa', 'A', ['192.168.1.20']),
    ep('thermostat.home.arpa', 'A', ['192.168.1.21']),
    ep('doorbell.home.arpa', 'A', ['192.168.1.22'], 300, { kudurru: { disabled: true, comment: 'replaced, keep for a week' } }),
    ep('laptop.home.arpa', 'A', ['192.168.1.10']),
    ep('phone.home.arpa', 'A', ['192.168.1.11']),
    ep('_ipp._tcp.home.arpa', 'SRV', ['0 0 631 printer.home.arpa.']),
    ep('home.arpa', 'TXT', ['v=spf1 -all']),
    ep('10.1.168.192.in-addr.arpa', 'PTR', ['laptop.home.arpa.']),
    ep('k8s.home.arpa', 'A', ['10.0.0.5', '10.0.0.6', '10.0.0.7']),
    ep('*.apps.home.arpa', 'A', ['10.0.0.100']),
    ep('grafana.home.arpa', 'CNAME', ['k8s.home.arpa.']),
    ep('mqtt.home.arpa', 'A', ['192.168.1.41']),
  ];
  const internal: Endpoint[] = [
    ep('example.internal', 'NS', ['ns1.example.internal.', 'ns2.example.internal.']),
    ep('ns1.example.internal', 'A', ['10.10.0.2']),
    ep('ns2.example.internal', 'A', ['10.10.0.3']),
    ep('example.internal', 'MX', ['10 mail.example.internal.', '20 mail2.example.internal.']),
    ep('mail.example.internal', 'A', ['10.10.0.25']),
    ep('mail2.example.internal', 'A', ['10.10.0.26']),
    ep('example.internal', 'TXT', ['v=spf1 mx -all']),
    ep('_dmarc.example.internal', 'TXT', ['v=DMARC1; p=reject; rua=mailto:dmarc@example.internal']),
    ep('example.internal', 'CAA', ['0 issue "letsencrypt.org"']),
    ep('www.example.internal', 'A', ['10.10.0.80']),
    ep('www.example.internal', 'AAAA', ['fd00:10::80']),
    ep('www.example.internal', 'HTTPS', ['1 . alpn=h2,h3']),
    ep('git.example.internal', 'A', ['10.10.0.81']),
    ep('grafana.example.internal', 'CNAME', ['www.example.internal.']),
    ep('_sip._udp.example.internal', 'SRV', ['10 60 5060 sip.example.internal.']),
    ep('sip.example.internal', 'A', ['10.10.0.90']),
    ep('example.internal', 'NAPTR', ['100 10 "S" "SIP+D2U" "" _sip._udp.example.internal.']),
    ep('_443._tcp.www.example.internal', 'TLSA', ['3 1 1 0c72ac70b745ac19998811b131d662c9ac69dbdbe7cb23e5b514b56664c5d3d6']),
    ep('bastion.example.internal', 'SSHFP', ['4 2 123456789abcdef67890123456789abcdef67890123456789abcdef123456789']),
    ep('_dns.example.internal', 'SVCB', ['1 ns1.example.internal. alpn=dot port=853']),
    ep('api.example.internal', 'A', ['10.10.0.100'], 60, { setIdentifier: 'blue' }),
    ep('api.example.internal', 'A', ['10.10.0.101'], 60, { setIdentifier: 'green' }),
    ep('vpn.example.internal', 'A', ['10.10.0.5']),
    ep('ldap.example.internal', 'A', ['10.10.0.10']),
    ep('old.example.internal', 'TYPE65280', ['\\# 4 0a0a0001'], 300, { kudurru: { comment: 'private RR type, raw rdata' } }),
    ep('metrics.example.internal', 'CNAME', ['grafana.example.internal.']),
    ep('ci.example.internal', 'A', ['10.10.0.82']),
    ep('ext.example.internal', 'A', ['10.10.0.200'], 120),
    ep('svc.example.internal', 'A', ['10.10.0.201'], 120),
    ep('cache.example.internal', 'A', ['10.10.0.202'], 120),
  ];
  // 20 + 30 = 50 endpoints across five record sets with three managers.
  return [
    { apiVersion: API, kind: 'DNSRecordSet', metadata: meta('home-core', 'file:objects.d/zones.yaml'), spec: { zoneRef: { name: 'home-arpa' }, endpoints: home.slice(0, 14) } },
    { apiVersion: API, kind: 'DNSRecordSet', metadata: meta('api-home-arpa', 'api'), spec: { zoneRef: { name: 'home-arpa' }, endpoints: home.slice(14) } },
    { apiVersion: API, kind: 'DNSRecordSet', metadata: meta('api-example-internal', 'api'), spec: { zoneRef: { name: 'example-internal' }, endpoints: internal.slice(0, 27) } },
    {
      apiVersion: API,
      kind: 'DNSRecordSet',
      metadata: meta('external-dns-ingress', 'integration:external-dns'),
      spec: { zoneRef: { name: 'example-internal' }, endpoints: internal.slice(27) },
    },
  ];
}

/**
 * 2,852 names shaped like the embedded starter list (Steven Black's
 * unified hosts reduced to domains), so the entries browser pages through
 * a list of the real size.
 */
export function starterEntries(): string[] {
  const words = ['ads', 'adserver', 'track', 'tracker', 'telemetry', 'metrics', 'pixel', 'analytics', 'banner', 'stats', 'beacon', 'click', 'counter', 'promo', 'sponsor'];
  const bases = ['adnet', 'clickstream', 'pixelhub', 'trackly', 'statcount', 'admetrics', 'bannerfarm', 'beaconly', 'promoserve', 'tagmanager', 'adsrv', 'datafeed', 'impress'];
  const tlds = ['com', 'net', 'io', 'org', 'biz', 'info'];
  const out = ['ads.google.com', 'tiktokv.com', 'doubleclick.net', 'googlesyndication.com', 'adservice.google.com'];
  for (let i = 0; out.length < 2852; i++) {
    const w = words[i % words.length] ?? 'ads';
    const b = bases[Math.floor(i / words.length) % bases.length] ?? 'adnet';
    const t = tlds[Math.floor(i / (words.length * bases.length)) % tlds.length] ?? 'com';
    const n = Math.floor(i / (words.length * bases.length * tlds.length));
    out.push(`${w}${n ? n : ''}.${b}.${t}`);
  }
  return out;
}

function buildLists(now: number): BlockList[] {
  const iso = (msAgo: number) => new Date(now - msAgo).toISOString();
  const starter = starterEntries();
  return [
    {
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('starter', 'bootstrap', { annotations: { 'kudurru.io/comment': 'Embedded starter list (Steven Black, MIT), 2,852 names' } }),
      spec: { mode: 'block', sources: [{ name: 'embedded', inline: starter, format: 'domains' }] },
      // Inline sources are compiled, never fetched: no lastFetched (listfetcher).
      status: { entries: starter.length, ruleCount: starter.length, invalid: 0, sources: [{ name: 'embedded', entries: starter.length, digest: 'sha256:9a1b' }], conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('stevenblack', 'api', { annotations: { 'kudurru.io/comment': 'Unified hosts' } }),
      spec: {
        mode: 'block',
        refreshInterval: '24h',
        // Two rules of the body switched off on this list only; one is no longer in the body.
        sources: [{ name: 'unified', url: 'https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts', format: 'hosts', exclude: ['ads.unified.example', 'track.unified.example', 'gone.tracker.example'] }],
      },
      status: {
        entries: 81234,
        ruleCount: 81234,
        invalid: 3,
        lastFetched: iso(3_600_000 * 4),
        sources: [{ name: 'unified', entries: 81234, excluded: 2, staleExcludes: ['gone.tracker.example'], invalid: 3, etag: '"5f2c"', digest: 'sha256:51c0', lastFetched: iso(3_600_000 * 4) }],
        conditions: ready(),
      },
    },
    {
      // Four sources of every kind, one turned off (spec.sources[].enabled, ux-plan C2).
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('family', 'api', { annotations: { 'kudurru.io/comment': 'Kids and guests' } }),
      spec: {
        mode: 'block',
        refreshInterval: '12h',
        response: 'nxdomain',
        sources: [
          { name: 'hagezi-pro', url: 'https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/pro.txt', format: 'adblock' },
          { name: 'oisd-nsfw', url: 'https://nsfw.oisd.nl/', format: 'adblock', subdomains: true },
          { name: 'gambling', url: 'https://raw.githubusercontent.com/StevenBlack/hosts/master/alternates/gambling-only/hosts', format: 'hosts', enabled: false },
          { name: 'extra', inline: ['roblox.com', 'fortnite.com', '*.epicgames.com'], format: 'domains' },
        ],
      },
      status: {
        entries: 312_407,
        ruleCount: 312_407,
        invalid: 12,
        unsupported: 214,
        lastFetched: iso(3_600_000 * 2),
        sources: [
          { name: 'hagezi-pro', entries: 168_220, invalid: 12, digest: 'sha256:aa01', etag: '"h1"', lastFetched: iso(3_600_000 * 2) },
          { name: 'oisd-nsfw', entries: 144_184, digest: 'sha256:aa02', lastFetched: iso(3_600_000 * 2) },
          { name: 'gambling', entries: 2_581, digest: 'sha256:aa03', lastFetched: iso(3_600_000 * 50), enabled: false },
          { name: 'extra', entries: 3 },
        ],
        conditions: ready(),
      },
    },
    {
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('oisd-small', 'kubernetes'),
      spec: { mode: 'block', refreshInterval: '12h', sources: [{ name: 'oisd', url: 'https://small.oisd.nl/', format: 'adblock' }] },
      status: {
        entries: 52011,
        ruleCount: 52011,
        invalid: 0,
        lastFetched: iso(3_600_000 * 30),
        sources: [{ name: 'oisd', entries: 52011, digest: 'sha256:0d9e', lastFetched: iso(3_600_000 * 30), error: 'GET https://small.oisd.nl/: context deadline exceeded (serving the cached body)' }],
        conditions: [{ type: 'Ready', status: 'True', reason: 'Degraded', message: 'serving the cached body; last fetch failed', lastTransitionTime: iso(3_600_000 * 6) }],
      },
    },
    {
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('regex-trackers', 'file:objects.d/lists.yaml'),
      spec: { mode: 'block', sources: [{ name: 'patterns', inline: ['/^telemetry\\./', '/^metrics\\./', '/^(ads?|track)[0-9]*\\./'], format: 'regex' }] },
      status: { entries: 3, ruleCount: 3, invalid: 0, sources: [{ name: 'patterns', entries: 3 }], conditions: ready() },
    },
    {
      // The Allowlist for everyone: structured entries of the source "ui"
      // (allowlist contract A), one from the query log, one from an approved
      // unblock request, a wildcard, a disabled one.
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('ui-allow', 'api', { annotations: { 'kudurru.io/comment': 'Allowed from the dashboard' } }),
      spec: {
        mode: 'allow',
        sources: [
          {
            name: 'ui',
            entries: [
              { value: 's.youtube.com', type: 'exact', comment: 'YouTube search suggestions', created: iso(3_600_000 * 24 * 9), createdBy: 'User:admin', origin: 'manual' },
              { value: 'clickserve.dartsearch.net', type: 'exact', created: iso(3_600_000 * 24 * 3), createdBy: 'User:admin', origin: 'querylog' },
              { value: '*.cdn.example-video.com', type: 'wildcard', comment: 'Video player assets', created: iso(3_600_000 * 30), createdBy: 'User:admin', modified: iso(3_600_000 * 5), origin: 'manual' },
              { value: 'doubleclick.net', type: 'exact', created: iso(3_600_000 * 4), createdBy: 'User:admin', origin: 'unblock', request: 'default/doubleclick-net-c0a8010a' },
              { value: 'ads.partner.example', type: 'exact', enabled: false, comment: 'Turn back on after the campaign', created: iso(3_600_000 * 24 * 20), createdBy: 'ServiceAccount:ci', origin: 'api' },
            ],
          },
        ],
      },
      status: { entries: 4, ruleCount: 4, sources: [{ name: 'ui', entries: 4, excluded: 1 }], conditions: ready() },
    },
    {
      // A group-scoped copy: allowed for the kids group only.
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('ui-allow-kids', 'api', { annotations: { 'kudurru.io/client-group': `${NS}/kids` } }),
      spec: {
        mode: 'allow',
        sources: [{ name: 'ui', entries: [{ value: 'scratch.mit.edu', type: 'exact', comment: 'School projects', created: iso(3_600_000 * 24 * 2), createdBy: 'User:admin', origin: 'manual' }] }],
      },
      status: { entries: 1, ruleCount: 1, sources: [{ name: 'ui', entries: 1 }], conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'BlockList',
      metadata: meta('ui-deny', 'api', { annotations: { 'kudurru.io/enabled': 'true' } }),
      spec: {
        mode: 'block',
        sources: [
          {
            name: 'ui',
            entries: [
              { value: 'tracking.example-shop.com', type: 'exact', created: iso(3_600_000 * 6), createdBy: 'User:admin', origin: 'querylog' },
              { value: '^ads?[0-9]*\\.', type: 'regex', comment: 'ad servers by name', created: iso(3_600_000 * 24 * 5), createdBy: 'User:admin', origin: 'manual' },
              { value: 'telemetry.tv.example', type: 'exact', created: iso(3_600_000 * 24 * 40), createdBy: 'system', origin: 'migrated' },
            ],
          },
        ],
      },
      status: {
        entries: 3,
        ruleCount: 3,
        sources: [{ name: 'ui', entries: 3 }],
        conditions: [{ type: 'Ready', status: 'False', reason: 'Invalid', message: 'line 2: "bad..domain" is not a domain name', lastTransitionTime: iso(600_000) }],
        invalid: 1,
      },
    },
  ];
}

function buildGroups(): ClientGroup[] {
  return [
    { apiVersion: API, kind: 'ClientGroup', metadata: meta('default', 'bootstrap', { annotations: { 'kudurru.io/comment': 'Every client' } }), spec: { clients: [{ cidr: '0.0.0.0/0' }, { cidr: '::/0' }] }, status: { members: 12, conditions: ready() } },
    {
      apiVersion: API,
      kind: 'ClientGroup',
      metadata: meta('kids', 'api'),
      spec: { clients: [{ ip: '192.168.1.30', name: 'kids-tablet' }, { ip: '192.168.1.31', name: 'kids-laptop', comment: 'school laptop' }, { mac: 'aa:bb:cc:dd:ee:01', name: 'switch' }] },
      status: { members: 2, conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'ClientGroup',
      metadata: meta('iot', 'file:objects.d/groups.yaml'),
      spec: { clients: [{ cidr: '192.168.1.20/30' }, { nameGlob: '*.iot.home.arpa' }] },
      status: { members: 3, conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'ClientGroup',
      metadata: meta('servers', 'api', { annotations: { 'kudurru.io/enabled': 'false', 'kudurru.io/comment': 'paused during the NAS migration' } }),
      spec: { clients: [{ ip: '192.168.1.40' }, { ip: '192.168.1.41' }, { cidr: '10.0.0.0/24' }] },
      status: { members: 3, conditions: ready() },
    },
  ];
}

function buildPolicies(): Policy[] {
  return [
    {
      apiVersion: API,
      kind: 'Policy',
      metadata: meta('default', 'bootstrap'),
      spec: { clientGroupRefs: ['default'], blockListRefs: ['starter', 'stevenblack', 'oisd-small', 'regex-trackers', 'ui-deny'], allowListRefs: ['ui-allow'], blockMode: 'zeroIP' },
      status: { conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'Policy',
      metadata: meta('kids-bedtime', 'api', { annotations: { 'kudurru.io/comment': 'Social media off on school nights' } }),
      spec: {
        clientGroupRefs: ['kids'],
        blockListRefs: ['starter', 'stevenblack', 'regex-trackers', 'family', 'ui-deny'],
        // The dashboard's allow and deny lists are attached to every policy the API manages.
        allowListRefs: ['ui-allow', 'ui-allow-kids'],
        schedule: { weekdays: ['Sun', 'Mon', 'Tue', 'Wed', 'Thu'], start: '21:00', end: '07:00', tz: 'America/Chicago' },
        safeSearch: true,
        priority: 20,
        blockMode: 'nxdomain',
      },
      status: { conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'Policy',
      metadata: meta('iot-strict', 'file:objects.d/policies.yaml'),
      spec: { clientGroupRefs: ['iot'], blockListRefs: ['stevenblack', 'regex-trackers'], allowListRefs: ['ui-allow'], priority: 10, queryLog: false, upstreamGroup: 'filtered' },
      status: { conditions: [{ type: 'Ready', status: 'True', reason: 'AsExpected', message: 'tie with default at priority 10 resolved by name', lastTransitionTime: '2026-10-10T06:00:00Z' }] },
    },
    {
      apiVersion: API,
      kind: 'Policy',
      metadata: meta('social-media', 'api', { annotations: { 'kudurru.io/comment': 'No social apps on the home network' } }),
      spec: { clientGroupRefs: ['default'], blockListRefs: ['ui-deny'], allowListRefs: ['ui-allow'], blockedServices: ['tiktok', 'facebook', 'instagram', '9gag'], safeSearch: true, priority: 5 },
      status: { conditions: ready() },
    },
    {
      apiVersion: API,
      kind: 'Policy',
      metadata: meta('streaming-off', 'api', { annotations: { 'kudurru.io/enabled': 'false', 'kudurru.io/comment': 'Paused until the exams are over' } }),
      spec: { clientGroupRefs: ['kids'], blockListRefs: ['ui-deny'], allowListRefs: ['ui-allow', 'ui-allow-kids'], blockedServices: ['youtube', 'netflix', 'twitch', 'roblox', 'fortnite', 'steam'], priority: 30, blockMode: 'blockPage' },
      status: { conditions: [{ type: 'Ready', status: 'False', reason: 'Disabled', message: 'kudurru.io/enabled is "false"', lastTransitionTime: '2026-10-09T06:00:00Z' }] },
    },
  ];
}

/** The policy the query log records for a client group (C3 attribution). */
export const POLICY_OF_GROUP: Record<string, string> = { default: 'default/social-media', kids: 'default/kids-bedtime', iot: 'default/iot-strict', servers: 'default/default' };

/** 24 h at a 5 minute step with a diurnal curve. */
function buildSeries(now: number, r: () => number): TimeseriesPoint[] {
  const step = 300_000;
  const end = Math.floor(now / step) * step;
  const out: TimeseriesPoint[] = [];
  for (let t = end - 288 * step + step; t <= end; t += step) {
    const hour = new Date(t).getUTCHours() - 5; // US Central-ish household
    const diurnal = 0.35 + 0.65 * Math.max(0, Math.sin(((hour + 24) % 24 - 6) / 18 * Math.PI));
    const total = Math.round((900 + r() * 300) * diurnal + 60);
    const blocked = Math.round(total * (0.12 + r() * 0.08));
    const cached = Math.round((total - blocked) * (0.45 + r() * 0.1));
    const authoritative = Math.round((total - blocked) * 0.06);
    const other = Math.round(total * 0.005);
    const forwarded = Math.max(0, total - blocked - cached - authoritative - other);
    out.push({ ts: new Date(t).toISOString(), total, blocked, cached, forwarded, authoritative, other });
  }
  return out;
}


export function makeQueryRow(id: number, ts: number, r: () => number, node = 'kudurru-0'): QueryRow {
  const client = pickSkewed(r, CLIENTS);
  const roll = r();
  const qtype = pick(r, QTYPES);
  const base = {
    id,
    ts: new Date(ts).toISOString(),
    node,
    proto: pick(r, PROTOS),
    client: { ip: client.ip, name: client.name, group: client.group },
    policy: POLICY_OF_GROUP[client.group] ?? 'default/default',
    qtype,
    qclass: 1,
    dnssec: 'insecure',
    flags: { RD: true, DO: r() < 0.3, TC: false, AD: false, CD: false, Cached: false, Stale: false, Prefetch: false, ECS: false, Traceparent: false },
  };
  if (roll < 0.17) {
    const b = pickSkewed(r, BLOCKED_DOMAINS);
    return {
      ...base,
      domain: b.domain,
      status: b.status,
      status_class: 'blocked',
      rcode: 'NOERROR',
      reply: { type: 'ip', time_ms: 0.08 + r() * 0.2, answer: qtype === 'AAAA' ? '::' : '0.0.0.0' },
      list: b.list,
      rule: b.rule,
      ...(b.status === 'blocked_cname' ? { cname: 'tracker-cname.example' } : {}),
    };
  }
  if (roll < 0.22) {
    const name = pick(r, LOCAL_NAMES);
    return {
      ...base,
      domain: name,
      status: 'authoritative',
      status_class: 'permitted',
      rcode: 'NOERROR',
      reply: { type: 'ip', time_ms: 0.05 + r() * 0.1, answer: '192.168.1.40' },
      zone: name.endsWith('home.arpa') ? 'home.arpa.' : 'example.internal.',
      dnssec: 'unknown',
    };
  }
  const domain = pickSkewed(r, PERMITTED_DOMAINS);
  if (roll < 0.62) {
    const stale = r() < 0.04;
    return {
      ...base,
      domain,
      status: stale ? 'cached_stale' : 'cached',
      status_class: 'cached',
      rcode: 'NOERROR',
      reply: { type: 'ip', time_ms: 0.03 + r() * 0.05, answer: `142.250.${Math.floor(r() * 255)}.${Math.floor(r() * 255)}` },
      upstream: pick(r, UPSTREAMS),
      flags: { ...base.flags, Cached: true, Stale: stale },
    };
  }
  if (roll < 0.985) {
    const cname = domain === 'www.youtube.com' ? 'youtube-ui.l.google.com' : undefined;
    return {
      ...base,
      domain,
      status: 'forwarded',
      status_class: 'permitted',
      rcode: qtype === 'MX' || qtype === 'SRV' ? 'NOERROR' : 'NOERROR',
      reply: { type: qtype === 'TXT' ? 'blob' : cname ? 'cname' : 'ip', time_ms: 8 + r() * 40, answer: cname ? `CNAME ${cname}` : '93.184.215.14' },
      upstream: pick(r, UPSTREAMS),
      dnssec: r() < 0.3 ? 'secure' : 'insecure',
      ...(cname ? { cname } : {}),
    };
  }
  const slow = r() < 0.5;
  const upstream = pick(r, UPSTREAMS);
  // The recursive group validates DNSSEC: its failures are bogus answers (EDE 6).
  const bogus = upstream.endsWith('/recursive');
  const timeout = slow && !bogus;
  return {
    ...base,
    domain,
    status: timeout ? 'timeout_upstream' : bogus ? 'dnssec_bogus' : 'servfail_upstream',
    status_class: 'error',
    rcode: 'SERVFAIL',
    reply: { type: 'servfail', time_ms: timeout ? 2000 : 30 + r() * 30 },
    upstream,
    ede: timeout ? 22 : bogus ? 6 : 23,
    ...(bogus ? { dnssec: 'bogus' } : {}),
  };
}

function buildQueries(now: number, r: () => number, n = 500): QueryRow[] {
  const rows: QueryRow[] = [];
  // Newest first, like GET /queries; spread over the last 24 h with a
  // denser recent hour.
  let t = now - 2_000;
  for (let i = 0; i < n; i++) {
    const id = n - i + 100_000;
    const node = r() < 0.7 ? 'kudurru-0' : 'kudurru-1';
    rows.push(makeQueryRow(id, t, r, node));
    t -= i < 200 ? 3_000 + r() * 15_000 : 60_000 + r() * 240_000;
  }
  return rows;
}

function buildNodes(): NodeInfo[] {
  // Only this node reports readiness; peers wait for scatter-gather.
  return [
    { name: 'kudurru-0', address: '192.168.1.2', self: true, leader: true, ready: true, version: 'v0.1.0-rc.1', state: 'Live' },
    { name: 'kudurru-1', address: '192.168.1.3', self: false, leader: false },
  ];
}

function buildMessages(): DiagnosisMessage[] {
  return [
    {
      severity: 'warning',
      source: 'blocklists',
      reason: 'ListUnreachable',
      object: `BlockList/${NS}/oisd-small`,
      message: 'BlockList default/oisd-small: last fetch failed, serving the cached body from 30 hours ago',
      hint: 'Check egress to small.oisd.nl or raise blocking.refreshInterval.',
      node: 'kudurru-0',
    },
    {
      severity: 'error',
      source: 'objects',
      reason: 'InvalidEntries',
      object: `BlockList/${NS}/ui-deny`,
      message: 'BlockList default/ui-deny has 1 invalid entry: line 2: "bad..domain" is not a domain name',
      node: 'kudurru-0',
    },
    {
      severity: 'info',
      source: 'policy',
      reason: 'PriorityTie',
      object: `Policy/${NS}/iot-strict`,
      message: 'Policies default/iot-strict and default/default both match 192.168.1.20/30 at priority 10; the name decides.',
      hint: 'Give one of them a higher priority.',
      node: 'kudurru-0',
    },
  ];
}

function buildAudit(now: number): AuditEvent[] {
  const actions: [AuditEvent['actor'], string, AuditEvent['resource'], string][] = [
    [{ kind: 'User', id: 'local:admin', name: 'admin' }, 'blocklist.update', { kind: 'BlockList', namespace: NS, name: 'stevenblack' }, 'success'],
    [{ kind: 'User', id: 'local:admin', name: 'admin' }, 'dnsrecordset.create', { kind: 'DNSRecordSet', namespace: NS, name: 'api-home-arpa' }, 'success'],
    [{ kind: 'User', id: 'oidc:robert', name: 'robert@example.com' }, 'policy.update', { kind: 'Policy', namespace: NS, name: 'kids-bedtime' }, 'success'],
    [{ kind: 'KubernetesServiceAccount', name: 'system:serviceaccount:kudurru:external-dns' }, 'dnsrecordset.apply', { kind: 'DNSRecordSet', namespace: NS, name: 'external-dns-ingress' }, 'success'],
    [{ kind: 'User', id: 'local:admin', name: 'admin' }, 'blocking.toggle', { kind: 'blocking' }, 'success'],
    [{ kind: 'User', id: 'oidc:robert', name: 'robert@example.com' }, 'clientgroup.delete', { kind: 'ClientGroup', namespace: NS, name: 'guests' }, 'success'],
    [{ kind: 'User', id: 'local:viewer', name: 'viewer' }, 'policy.update', { kind: 'Policy', namespace: NS, name: 'default' }, 'denied'],
    [{ name: 'bootstrap' }, 'blocklist.create', { kind: 'BlockList', namespace: NS, name: 'starter' }, 'success'],
  ];
  // Kept newest first; ids grow with time like the sqlite recorder's.
  return actions.map(([actor, action, resource, result], i) => ({
    id: 1000 - i,
    ts: new Date(now - i * 3_100_000).toISOString(),
    node: 'kudurru-0',
    actor,
    action,
    resource,
    result,
    ...(result === 'denied' ? { reason: 'needs policies.write at cluster scope' } : {}),
    ...(actor.kind === 'KubernetesServiceAccount' ? { authz: 'sar' } : actor.kind ? { authz: 'binding' } : {}),
    request: actor.kind ? { ip: '192.168.1.10', method: 'PUT', path: '/api/v1/objects' } : {},
  }));
}

/** Sets a dotted path in a nested document. */
export function setPath(tree: Record<string, unknown>, path: string, v: unknown): void {
  const segs = path.split('.');
  let cur = tree;
  for (const seg of segs.slice(0, -1)) {
    const next = cur[seg];
    if (!next || typeof next !== 'object' || Array.isArray(next)) cur[seg] = {};
    cur = cur[seg] as Record<string, unknown>;
  }
  cur[segs[segs.length - 1] as string] = v;
}

/** The settings document of one scope: every schema key at its default (writeOnly redacted), then the overrides. */
export function settingsDoc(schema: SettingKey[], scope: 'cluster' | 'node', overrides: Record<string, unknown>): Record<string, unknown> {
  const tree: Record<string, unknown> = {};
  for (const k of schema) {
    if (k.scope !== scope) continue;
    setPath(tree, k.path, k.writeOnly ? '<redacted>' : k.path in overrides ? overrides[k.path] : structuredClone(k.default));
  }
  return tree;
}

/** Cluster values that differ from the defaults (upstreams.groups is a map keyed by group name). */
const CLUSTER_VALUES: Record<string, unknown> = {
  'upstreams.groups': {
    default: { servers: ['cloudflare=tls://1.1.1.1:853', 'quad9=tls://9.9.9.9:853'], strategy: 'parallel_best', timeout: '2s' },
    filtered: { servers: ['https://dns.google/dns-query'], strategy: 'strict', timeout: '3s' },
    // GET /settings renders a recursive group's missing servers as null.
    resolver: { mode: 'recursive', servers: null, strategy: '', timeout: '4s' },
  },
  'upstreams.conditional': { 'corp.example': 'filtered' },
  'blocking.defaultResponse': 'zeroIP',
  'blocking.blockTTL': '1m0s',
  'cache.maxEntries': 100000,
  'querylog.privacy': 'full',
};

const NODE_VALUES: Record<string, unknown> = {
  'node.name': 'kudurru-0',
  'log.level': 'info',
  'log.format': 'json',
};

function withEnvLocks(schema: SettingKey[]): SettingKey[] {
  // Mirrors config_test.go: these keys come from the environment in the
  // standard compose file; log.level is env-locked here too so the UI has
  // an env-locked key that is not also host-only.
  const locked = new Set(['listeners.api.address', 'listeners.proxyProtocolFrom', 'node.name', 'log.level']);
  return schema.map((k) => (locked.has(k.path) ? { ...k, envLocked: true } : k));
}

/** A fresh database; handlers mutate it, tests call resetDB(). */
export function createDB(now = FIXED_NOW): MockDB {
  const r = rng(20261010);
  const zones = buildZones();
  const recordSets = buildRecordSets();
  for (const z of zones) {
    if (z.status) {
      z.status.recordCount = recordSets
        .filter((rs) => rs.spec.zoneRef.name === z.metadata.name)
        .reduce((n, rs) => n + rs.spec.endpoints.reduce((m, e) => m + e.targets.length, 0), 0);
    }
  }
  const queries = buildQueries(now, r);
  const schema = withEnvLocks((schemaJSON as { items: SettingKey[] }).items);
  return {
    now,
    zones,
    secondaryRuntime: {},
    rpzFeeds: [],
    stubRuntime: {},
    recordSets,
    lists: buildLists(now),
    groups: buildGroups(),
    policies: buildPolicies(),
    queries,
    series: buildSeries(now, r),
    nodes: buildNodes(),
    messages: buildMessages(),
    audit: buildAudit(now),
    settings: settingsDoc(schema, 'cluster', CLUSTER_VALUES),
    nodeConfig: settingsDoc(schema, 'node', NODE_VALUES),
    settingsPersisted: true,
    schema,
    blocking: { blocking: true },
    tokens: [
      {
        id: 'tk1a2b3c',
        description: 'grafana',
        owner: { kind: 'User', name: 'admin', id: 'local:admin', provider: 'local' },
        createdAt: '2026-09-20T10:00:00Z',
        expiresAt: null,
        lastUsedAt: new Date(now - 120_000).toISOString(),
        lastUsedIP: '192.168.1.40',
      },
    ],
    users: [
      { username: 'admin', password: 'admin', name: 'admin', roles: ['admin'] },
      { username: 'viewer', password: 'viewer', name: 'viewer', roles: ['viewer'] },
      { username: 'auditor', password: 'auditor', name: 'auditor', roles: ['auditor'] },
    ],
    session: null,
    nextQueryID: 100_501,
    rv: 100,
    unblock: buildUnblockRequests(now),
    edgeBlocks: [
      { id: '3f9a1c0d7e2b4a65', prefix: '203.0.113.0/24', createdAt: new Date(now - 600_000).toISOString(), until: new Date(now + 3_000_000).toISOString(), createdBy: 'User:admin', reason: 'scanner' },
    ],
    edgeBlockRevision: 4,
    querylogSinks: [
      { name: 'clickhouse-main', type: 'clickhouse', raw: false, queued: 12, queue_size: 10_000, sent: 482_113, dropped: 0, errors: 0, last_success: new Date(now - 4_000).toISOString() },
      { name: 'loki', type: 'loki', raw: false, queued: 10_000, queue_size: 10_000, sent: 3_200, dropped: 1_877, errors: 41, last_success: new Date(now - 900_000).toISOString() },
      { name: 'collector', type: 'dnstap', raw: true, queued: 0, queue_size: 10_000, sent: 0, dropped: 0, errors: 3 },
    ],
    createdRoleBindings: [],
    authCapabilities: { factorManagement: true, localUserCommands: true, iamObjectCommands: true },
    license: {
      state: 'active',
      plan: 'personal',
      licensee: 'Homelab Hank',
      defaultNamespace: 'default',
      id: 'lic_mock0000001',
      source: 'file /var/lib/kudurru/license.key',
      nodes: 3,
      nodesInUse: 2,
      overLimit: false,
      devices: 100,
      devicesInUse: 0,
      devicesOverLimit: false,
      features: [...ALL_FEATURES],
      policyLimit: 0,
      expiresAt: new Date(now + 700 * 86_400_000).toISOString(),
      graceEndsAt: new Date(now + 730 * 86_400_000).toISOString(),
      took_ms: 0,
    },
  };
}

// ---------------------------------------------------------------------------
// Unblock requests (internal/api/unblock.go shapes): three pending (one
// with a hostile name and reason that must render as text, one with the
// client anonymised to its network, one hidden), one approval for a day,
// one denial that revoked an earlier approval, one expired.

/** The request whose requester typed markup (rendered as text, never HTML). */
export const HOSTILE = '<img src=x onerror=alert(1)>';

export function buildUnblockRequests(now: number): UnblockRequest[] {
  const at = (ms: number) => new Date(now + ms).toISOString().replace(/\.\d{3}Z$/, 'Z');
  const H = 3_600_000;
  const base = { namespace: NS, history: [] as UnblockRequest['history'], submissions: 1 };
  return [
    {
      ...base,
      name: 'tiktokv-com-c0a8011e',
      domain: 'tiktokv.com',
      client: '192.168.1.30',
      clientPrivacy: 'full',
      groups: ['default/kids'],
      policies: ['default/kids-bedtime', 'default/streaming-off'],
      node: 'kudurru-0',
      requesterName: 'Mia',
      reason: 'I need it for the school video project, due tomorrow.',
      block: { kind: 'list', list: 'default/starter', rule: 'tiktokv.com', policy: 'default/kids-bedtime' },
      createdAt: at(-3 * H),
      requestedAt: at(-600_000),
      submissions: 2,
      state: 'Pending',
      expiresAt: at(7 * 24 * H),
      resourceVersion: '201',
    },
    {
      ...base,
      name: 'graph-facebook-com-c0a80100',
      domain: 'graph.facebook.com',
      client: '192.168.1.0',
      clientPrivacy: 'prefix',
      groups: ['default/default'],
      policies: ['default/social-media', 'default/default'],
      node: 'kudurru-1',
      requesterName: HOSTILE,
      contact: 'guest@example.com',
      reason: `${HOSTILE} please`,
      block: { kind: 'list', list: 'default/oisd-small', rule: '||graph.facebook.com^', policy: 'default/social-media' },
      createdAt: at(-H),
      requestedAt: at(-H),
      state: 'Pending',
      expiresAt: at(7 * 24 * H - H),
      resourceVersion: '202',
    },
    {
      ...base,
      name: 'www-roblox-com-7d1e9a40',
      domain: 'www.roblox.com',
      clientPrivacy: 'hidden',
      groups: [],
      policies: ['default/default'],
      node: 'kudurru-0',
      reason: 'Game night with the cousins',
      block: { kind: 'service', list: 'service:roblox', rule: '||roblox.com^', policy: 'default/streaming-off' },
      createdAt: at(-3 * H),
      requestedAt: at(-3 * H),
      state: 'Pending',
      expiresAt: at(7 * 24 * H - 3 * H),
      resourceVersion: '203',
    },
    {
      ...base,
      name: 'doubleclick-net-c0a8010a',
      domain: 'doubleclick.net',
      client: '192.168.1.10',
      clientPrivacy: 'full',
      groups: ['default/default'],
      policies: ['default/social-media', 'default/default'],
      node: 'kudurru-0',
      contact: 'robert@example.com',
      reason: 'The shop checkout breaks without it',
      block: { kind: 'list', list: 'default/stevenblack', rule: '0.0.0.0 doubleclick.net', policy: 'default/social-media' },
      createdAt: at(-5 * H),
      requestedAt: at(-5 * H),
      state: 'Approved',
      decidedBy: 'admin',
      decidedAt: at(-4 * H),
      note: 'Allowed for a day',
      allow: { scope: 'everyone', match: 'exact', list: 'default/ui-allow', entry: 'doubleclick.net', added: true, policies: ['default/default', 'default/social-media'], expiresAt: at(20 * H) },
      resourceVersion: '204',
    },
    {
      ...base,
      name: 'metrics-roku-com-c0a80114',
      domain: 'metrics.roku.com',
      client: '192.168.1.20',
      clientPrivacy: 'full',
      groups: ['default/iot'],
      policies: ['default/iot-strict'],
      node: 'kudurru-0',
      block: { kind: 'list', list: 'default/regex-trackers', rule: '/^metrics\\./', policy: 'default/iot-strict' },
      createdAt: at(-72 * H),
      requestedAt: at(-30 * H),
      submissions: 2,
      state: 'Denied',
      decidedBy: 'admin',
      decidedAt: at(-26 * H),
      note: 'Telemetry stays blocked',
      history: [
        {
          state: 'Approved',
          decidedBy: 'admin',
          decidedAt: at(-70 * H),
          allow: { scope: 'group', match: 'subdomains', group: 'default/iot', list: 'default/ui-allow-iot', entry: '||metrics.roku.com^', added: true, policies: [], removed: at(-26 * H) },
        },
      ],
      resourceVersion: '205',
    },
    {
      ...base,
      name: 'cdn-tracker-cname-example-c0a8010b',
      domain: 'cdn.tracker-cname.example',
      client: '192.168.1.11',
      clientPrivacy: 'full',
      groups: ['default/default'],
      policies: ['default/social-media', 'default/default'],
      node: 'kudurru-0',
      block: { kind: 'cname', list: 'default/stevenblack', rule: '0.0.0.0 tracker-cname.example', policy: 'default/social-media' },
      createdAt: at(-9 * 24 * H),
      requestedAt: at(-9 * 24 * H),
      state: 'Expired',
      resourceVersion: '206',
    },
  ];
}
