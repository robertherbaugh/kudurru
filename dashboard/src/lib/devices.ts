// Managed devices: the words for what a device and the server report, the
// address fields of "Add a device", and who may add another one. Pure, so the
// pages, the mocks and the tests share it (dev-docs/device-agent.md 2.1, 5.11,
// 8.2 and 10.3).
import type { DeviceEndpointSetting, DeviceInfo, DevicePlatform, DeviceSeats, DeviceSetup, DeviceTokenInfo } from '../api/types';
import type { EnumOption } from '../components/fields/EnumSelect';
import { formatExact } from './format';

// ---------------------------------------------------------------------------
// Names

/** What precedes a device's name in the query log and the client list
 * (internal/querylog DeviceNamePrefix). */
export const DEVICE_NAME_PREFIX = 'device:';

export function isDeviceName(client: string | undefined): boolean {
  return client !== undefined && client.startsWith(DEVICE_NAME_PREFIX) && client.length > DEVICE_NAME_PREFIX.length;
}

/** A client as people read it: a device without its prefix. */
export function clientLabel(client: string): string {
  return isDeviceName(client) ? client.slice(DEVICE_NAME_PREFIX.length) : client;
}

export function deviceHref(d: Pick<DeviceInfo, 'id'>): string {
  return `/devices/${encodeURIComponent(d.id)}`;
}

/** What a device is called in a sentence: its display name, else its name. */
export function deviceTitle(d: Pick<DeviceInfo, 'displayName' | 'name'>): string {
  return d.displayName || d.name;
}

/** The server's rule for a name (DeviceUpdate.name). */
export const DEVICE_NAME_RE = /^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/;

export function deviceNameError(v: string): string | null {
  return DEVICE_NAME_RE.test(v) ? null : 'Up to 40 small letters, digits and hyphens, such as danas-laptop';
}

export function platformLabel(p: DevicePlatform): string {
  switch (p) {
    case 'macos':
      return 'macOS';
    case 'windows':
      return 'Windows';
    case 'linux':
      return 'Linux';
    default:
      return 'Other';
  }
}

export const STATE_OPTIONS: EnumOption[] = [
  { value: 'active', label: 'Active' },
  { value: 'pending', label: 'Waiting for approval' },
  { value: 'disabled', label: 'Disabled' },
];

// ---------------------------------------------------------------------------
// What a device reports (5.11). Every sentence here repeats a claim of the
// device; the server cannot see whether DNS on the laptop is really in use.

export type DotTone = 'success' | 'warning' | 'error' | 'neutral';

export interface DeviceHealth {
  tone: DotTone;
  label: string;
  /** One sentence for the detail page and the tooltip. */
  text: string;
}

const PROTECTION: Record<string, DeviceHealth> = {
  protected: { tone: 'success', label: 'Protected', text: 'Its DNS goes through this server.' },
  unprotected: { tone: 'warning', label: 'Not protected', text: 'It uses the DNS of the network it is in, without filtering.' },
  blocked: { tone: 'error', label: 'No DNS', text: 'It answers no names, because the server is out of reach and its group is set to block.' },
  portal: { tone: 'warning', label: 'Signing in', text: 'It uses the DNS of the network for a short time, so that the sign-in page of the Wi-Fi can open.' },
  paused: { tone: 'warning', label: 'Paused', text: 'Somebody at the device paused it. It uses the DNS of the network it is in.' },
  trusted_network: { tone: 'success', label: 'Trusted network', text: 'It is in a trusted network and uses the DNS of that network.' },
};

/** After this long without a word, a device's last report says nothing about now. */
const SILENT_AFTER_MS = 24 * 3_600_000;

/** How a device is doing, as one word with a color and one sentence. */
export function deviceHealth(d: Pick<DeviceInfo, 'state' | 'kind' | 'status'>, now = Date.now()): DeviceHealth {
  if (d.state === 'pending') return { tone: 'warning', label: 'Waiting for approval', text: 'It has no DNS from this server until somebody approves it.' };
  if (d.state === 'disabled') return { tone: 'neutral', label: 'Disabled', text: 'This server refuses it until it is enabled again.' };
  if (!d.status) return { tone: 'neutral', label: 'Not seen yet', text: 'It has not asked this server anything since it was added.' };
  if (d.kind === 'profile') return { tone: 'neutral', label: 'Seen', text: 'It uses a profile, which never reports how it is doing.' };
  const known = PROTECTION[d.status.protection];
  if (known?.tone === 'success' && now - Date.parse(d.status.lastSeen) > SILENT_AFTER_MS) {
    const said = d.status.protection === 'trusted_network' ? 'was in a trusted network' : 'was protected';
    return { tone: 'neutral', label: 'Silent', text: `It last said that it ${said}, and nothing for more than a day. It may be switched off. If somebody uses it, look at the agent on it.` };
  }
  if (known) return known;
  return { tone: 'neutral', label: d.status.protection || 'No report', text: d.status.protection ? 'This dashboard does not know this state yet.' : 'It has used this server, but has not reported how it is doing.' };
}

const REASONS: Record<string, string> = {
  server_unreachable: 'The server did not answer from this network.',
  lan_only: 'This server has no address that works away from home.',
  server_draining: 'The server was restarting.',
  server_unavailable: 'The server answered, but could not look up names.',
  device_unknown: 'The server did not know the device.',
  device_disabled: 'The device was disabled.',
  device_expired: 'The key of the device had expired. Use Reconnect.',
  pin_mismatch: 'Another machine answered at the address of this server.',
  bad_certificate: 'The certificate of the server was not accepted.',
  clock_wrong: 'The clock of the device was wrong.',
  wrong_server: 'Another kudurru server answered.',
  no_network: 'The device had no network.',
  no_network_dns: 'The network gave the device no DNS server.',
  captive_portal: 'The network asked for a sign-in.',
  paused_by_user: 'Somebody at the device paused it.',
  trusted_network: 'The device was in a trusted network.',
  dns_bypassed: 'Another program on the device changed its DNS settings.',
  port53_busy: 'Another program on the device used the DNS port.',
  loopback_blocked: 'A firewall on the device blocked the agent.',
  config_unsupported: 'The agent is too old for the settings of its group. Update it.',
  credential_ignored: 'Something in front of the server removed the key of the device.',
  not_running: 'The agent was not running, for example because the device was switched off hard.',
};

/** Why a device was not protected; the code itself for one from a newer agent. */
export function reasonText(reason: string): string {
  return REASONS[reason] ?? reason;
}

/** The reason of the last report. An agent says "not running" about itself only once: when somebody removes it. */
export function currentReasonText(reason: string): string {
  return reason === 'not_running' ? 'The agent was removed or stopped on this computer. Revoke the device if it does not come back.' : reasonText(reason);
}

const ENDPOINT_REASONS: Record<string, string> = {
  resolve_failed: 'The name could not be found',
  timeout: 'No answer',
  refused: 'Nothing listens there',
  pin_mismatch: 'Another machine answered',
  bad_certificate: 'Certificate not accepted',
  wrong_server: 'Another kudurru server answered',
  denied: 'The device was refused',
  unavailable: 'The server could not look up names',
  credential_ignored: 'Something removed the key of the device',
  http_error: 'Unexpected answer',
};

export function endpointReasonText(reason: string): string {
  return ENDPOINT_REASONS[reason] ?? reason;
}

const TAMPER: Record<string, string> = {
  dns_settings_changed: 'The DNS settings were changed',
  service_stopped: 'The agent was stopped',
  agent_killed: 'The agent was ended by force',
  clock_set_back: 'The clock was set back',
  state_restored: 'An old copy of the agent’s files was restored',
  uninstall_refused: 'Somebody tried to remove the agent without the code',
};

export function tamperText(kind: string): string {
  return TAMPER[kind] ?? kind;
}

export function strictText(strict: string): string {
  switch (strict) {
    case 'off':
      return 'Off';
    case 'active':
      return 'On';
    case 'failed':
      return 'Could not be turned on';
    default:
      return '–';
  }
}

// ---------------------------------------------------------------------------
// How a device got here

/** The ID of the link that enrolled a device, or undefined. */
export function enrollingToken(d: Pick<DeviceInfo, 'enrolledVia'>): string | undefined {
  return d.enrolledVia.startsWith('token:') ? d.enrolledVia.slice('token:'.length) : undefined;
}

export function enrolledViaText(d: Pick<DeviceInfo, 'enrolledVia' | 'approvedBy'>): string {
  const how = enrollingToken(d)
    ? `Link ${enrollingToken(d)}`
    : ({ browser: 'Confirmed in the browser', profile: 'Profile', file: 'A file on the server' } as Record<string, string>)[d.enrolledVia] ?? d.enrolledVia;
  return d.approvedBy ? `${how}, approved by ${d.approvedBy}` : how;
}

/** Whether a link still lets a machine in. */
export function tokenUsable(t: Pick<DeviceTokenInfo, 'expiresAt' | 'maxUses' | 'uses'>, now = Date.now()): boolean {
  return (t.expiresAt === null || Date.parse(t.expiresAt) > now) && (t.maxUses === 0 || t.uses < t.maxUses);
}

/** "Used", "Expired" or undefined while the link still works. */
export function tokenEnded(t: Pick<DeviceTokenInfo, 'expiresAt' | 'maxUses' | 'uses'>, now = Date.now()): string | undefined {
  if (tokenUsable(t, now)) return undefined;
  return t.maxUses !== 0 && t.uses >= t.maxUses ? 'Used' : 'Expired';
}

export function usesText(t: Pick<DeviceTokenInfo, 'maxUses' | 'uses'>): string {
  return t.maxUses === 0 ? `${formatExact(t.uses)}, no limit` : `${formatExact(t.uses)} of ${formatExact(t.maxUses)}`;
}

/** How a link is called in a sentence. */
export function tokenTitle(t: Pick<DeviceTokenInfo, 'id' | 'description'>): string {
  return t.description || `Link ${t.id}`;
}

/**
 * The links that would still let the machine of a revoked device in: the one
 * that enrolled it, when it has uses left (2.2).
 */
export function readmittingTokens(devices: Pick<DeviceInfo, 'id' | 'enrolledVia'>[], tokens: DeviceTokenInfo[], now = Date.now()): DeviceTokenInfo[] {
  const ids = new Set(devices.map(enrollingToken));
  const revoked = new Set(devices.map((d) => d.id));
  return tokens.filter((t) => (ids.has(t.id) || (t.device !== '' && revoked.has(t.device))) && tokenUsable(t, now));
}

// ---------------------------------------------------------------------------
// The license, for a user who may not read it (DeviceSeats)

export interface SeatsLock {
  title: string;
  description: string;
}

/** Why no device can be added, or null. The same words as enrollmentLock of
 * lib/license.ts, from the numbers that GET /devices carries. */
export function seatsLock(s: DeviceSeats | undefined): SeatsLock | null {
  switch (s?.reason) {
    case undefined:
    case '':
      return null;
    case 'no_license':
      return LOCKS.none;
    case 'expired':
      return LOCKS.expired;
    case 'invalid':
      return LOCKS.invalid;
    case 'limit_reached':
      return LOCKS.full(s.limit);
    default:
      return LOCKS.notIncluded;
  }
}

/** The sentences of a refused enrollment (license.md 5 of the design). */
export const LOCKS = {
  none: { title: 'Adding devices needs a license key', description: 'For personal use at home the key is free and covers 100 devices. Ask for it on kudurru.io, and it comes by email after a review.' },
  expired: { title: 'The license key has expired', description: 'Enrolled devices keep working. Renew the key to add devices.' },
  invalid: { title: 'The license key is invalid', description: 'Enrolled devices keep working. Fix the key to add devices.' },
  notIncluded: {
    title: 'This license does not include devices',
    description: 'Managed devices are licensed by number and quoted for each customer. Write to hello@kudurru.io.',
  },
  full: (limit: number): SeatsLock => ({
    title: `All ${formatExact(limit)} licensed devices are in use`,
    description: 'Revoke a device you no longer use, or ask for a license with more devices.',
  }),
};

/** "3 of 100 devices" beside the page title. */
export function seatsLabel(s: DeviceSeats): string {
  if (s.limit > 0) return `${formatExact(s.inUse)} of ${formatExact(s.limit)} devices`;
  return `${formatExact(s.inUse)} device${s.inUse === 1 ? '' : 's'}`;
}

// ---------------------------------------------------------------------------
// Addresses. People type a name or an address; the setting is a DNS over HTTPS
// URL. At home the port is that of the devices listener, 8443 without another
// setting. From outside the preferred port is 443, because some networks allow
// only that one (2.1).

export type AddressScope = DeviceEndpointSetting['scope'];

const DNS_PATH = '/dns-query';
const DEFAULT_PORT: Record<AddressScope, string> = { lan: '8443', public: '443' };

/** The port of the devices listener. Before it runs, the suggested addresses carry it. */
export function listenerPort(s: Pick<DeviceSetup, 'listener' | 'candidates'>): string {
  const own = /:(\d+)$/.exec(s.listener.address)?.[1];
  if (own && own !== '0') return own;
  const suggested = s.candidates[0]?.dns;
  return suggested ? new URL(suggested).port || '443' : DEFAULT_PORT.lan;
}

const IPV4 = /^(\d{1,3})(\.\d{1,3}){3}$/;

/** Whether a host is an address and not a name. */
export function isBareAddress(input: string): boolean {
  const host = hostOf(input);
  return host !== undefined && (IPV4.test(host) || host.includes(':'));
}

/** The host of what somebody typed, without brackets. */
function hostOf(input: string): string | undefined {
  const url = parseAddress(input, 'lan');
  return typeof url === 'string' || !url ? undefined : url.hostname.replace(/^\[|\]$/g, '');
}

function parseAddress(input: string, scope: AddressScope, lanPort = DEFAULT_PORT.lan): URL | string | undefined {
  const text = input.trim();
  if (!text) return undefined;
  const wrong = 'A name or an address, such as dns.home.example or 192.0.2.10';
  if (/\s/.test(text)) return wrong;
  if (/^http:\/\//i.test(text)) return 'Devices only use https';
  const full = /^https:\/\//i.test(text);
  if (!full && /^[a-z][a-z0-9+.-]*:\/\//i.test(text)) return wrong;
  // A second colon outside brackets is an IPv6 address, not a port.
  const host = !full && !text.startsWith('[') && (text.match(/:/g) ?? []).length > 1 ? `[${text}]` : text;
  let url: URL;
  try {
    url = new URL(full ? text : `https://${host}`);
  } catch {
    return wrong;
  }
  if (url.username || url.password || url.search || url.hash) return wrong;
  const name = url.hostname.toLowerCase();
  if (!/^[a-z0-9._-]+$/.test(name) && !name.startsWith('[')) return wrong;
  // The URL parser completes "192.0.2" to another address; take only what was typed.
  if (IPV4.test(name) && !host.includes(name)) return wrong;
  if (name === 'localhost' || name.endsWith('.localhost') || name.startsWith('127.') || name === '[::1]' || name === '0.0.0.0' || name === '[::]') {
    return 'This name means the laptop itself. Use the address of this server in your network.';
  }
  if (!full) {
    // https drops its own port, so ask the text whether one was written.
    const typed = /:(\d+)(?:\/.*)?$/.exec(host.replace(/^\[[^\]]*\]/, ''))?.[1];
    url.port = typed ?? (scope === 'lan' ? lanPort : DEFAULT_PORT[scope]);
  }
  if (url.pathname === '/' || url.pathname === '') url.pathname = DNS_PATH;
  return url;
}

/** Why an address cannot be used, or null; an empty field is no error. */
export function addressError(input: string, scope: AddressScope): string | null {
  const url = parseAddress(input, scope);
  return typeof url === 'string' ? url : null;
}

/** The DNS over HTTPS URL of what somebody typed; undefined for nothing or an error. */
export function addressURL(input: string, scope: AddressScope, lanPort?: string): string | undefined {
  const url = parseAddress(input, scope, lanPort);
  return typeof url === 'string' || !url ? undefined : url.toString();
}

/** A saved URL as the field shows it: no scheme, path or port that goes without saying.
 * With a listener on another port than 8443 every port at home is shown. */
export function addressText(dns: string, scope: AddressScope, lanPort = DEFAULT_PORT.lan): string {
  let url: URL;
  try {
    url = new URL(dns);
  } catch {
    return dns;
  }
  if (url.pathname !== DNS_PATH) return dns;
  const port = url.port || '443';
  const host = url.hostname;
  return port === DEFAULT_PORT[scope] && (scope === 'public' || lanPort === port) ? host.replace(/^\[|\]$/g, '') : `${host}:${port}`;
}

/** An endpoint that the two fields of the dialog can say completely. */
function isSimple(e: DeviceEndpointSetting): boolean {
  return !e.api && !e.addresses?.length && (!e.trust || e.trust === 'auto');
}

export interface AddressDraft {
  home: string;
  away: string;
}

/** What the address fields start with: the saved endpoints, else the best suggestion. */
export function addressDraft(s: Pick<DeviceSetup, 'endpoints' | 'candidates' | 'listener'>): AddressDraft {
  const port = listenerPort(s);
  const saved = (scope: AddressScope) => s.endpoints.find((e) => e.scope === scope);
  const home = saved('lan');
  const away = saved('public');
  const suggestion = s.endpoints.length === 0 ? s.candidates[0]?.dns : undefined;
  return {
    home: home ? addressText(home.dns, 'lan', port) : suggestion ? addressText(suggestion, 'lan', port) : '',
    away: away ? addressText(away.dns, 'public') : '',
  };
}

/** Whether somebody configured addresses that the two fields cannot express;
 * the dialog then shows them and leaves changes to Settings. */
export function hasOwnAddresses(s: Pick<DeviceSetup, 'endpoints'>): boolean {
  return s.endpoints.some((e) => !isSimple(e));
}

function freeID(base: string, taken: Set<string>): string {
  let id = base;
  for (let n = 2; taken.has(id); n++) id = `${base}-${n}`;
  taken.add(id);
  return id;
}

/** The endpoint entries that a draft adds: a changed address becomes one more entry, because
 * enrolled laptops know only the old one until they were at home once (2.1). */
export function newEndpoints(saved: DeviceEndpointSetting[], d: AddressDraft, lanPort?: string): DeviceEndpointSetting[] {
  const taken = new Set(saved.map((e) => e.id));
  const out: DeviceEndpointSetting[] = [];
  for (const [text, scope, base] of [[d.home, 'lan', 'home'], [d.away, 'public', 'away']] as const) {
    const dns = addressURL(text, scope, lanPort);
    if (dns && !saved.some((e) => e.dns === dns)) out.push({ id: freeID(base, taken), dns, scope });
  }
  return out;
}

/** devices.endpoints after the dialog. Laptops try them in this order, and the dialog shows the
 * first of each kind: a new address goes before the old ones of its kind, those at home first. */
export function mergeEndpoints(saved: DeviceEndpointSetting[], added: DeviceEndpointSetting[]): DeviceEndpointSetting[] {
  // Empty optional fields would be written to the settings as if somebody chose them.
  const clean = saved.map((e) => ({
    id: e.id,
    dns: e.dns,
    ...(e.api ? { api: e.api } : {}),
    ...(e.addresses?.length ? { addresses: e.addresses } : {}),
    ...(e.trust && e.trust !== 'auto' ? { trust: e.trust } : {}),
    scope: e.scope,
  }));
  const outside = clean.findIndex((e) => e.scope === 'public');
  const at = outside < 0 ? clean.length : outside;
  return [...added.filter((e) => e.scope === 'lan'), ...clean.slice(0, at), ...added.filter((e) => e.scope === 'public'), ...clean.slice(at)];
}

/** "Reached from outside": the newest success at a public endpoint, by the
 * reports of one device and the public endpoints of the setup. */
export function reachedFromOutside(d: Pick<DeviceInfo, 'status'>, endpoints: DeviceEndpointSetting[]): string | undefined {
  const outside = new Set(endpoints.filter((e) => e.scope === 'public').map((e) => e.id));
  return (d.status?.endpoints ?? [])
    .filter((e) => e.ok && outside.has(e.id))
    .map((e) => e.checkedAt)
    .sort()
    .at(-1);
}

/** The endpoints a native profile can use: those with a certificate of a public authority. An
 * endpoint that says nothing about it has one when its agent API is on another host or port
 * (internal/config DeviceEndpoints). */
export function profileEndpoints(endpoints: DeviceEndpointSetting[]): DeviceEndpointSetting[] {
  const elsewhere = (e: DeviceEndpointSetting) => {
    try {
      return !!e.api && new URL(e.api).origin !== new URL(e.dns).origin;
    } catch {
      return false;
    }
  };
  return endpoints.filter((e) => e.trust === 'webpki' || ((!e.trust || e.trust === 'auto') && elsewhere(e)));
}

/** The address of a client in the query log. Without devices.recordAddress the log keeps
 * 0.0.0.0 for a device, which is no address (internal/stages/log). */
export function clientAddress(c: { ip: string; name?: string | undefined }): string {
  return isDeviceName(c.name) && c.ip === '0.0.0.0' ? '' : c.ip;
}

/** Where the installers are published. */
export const DOWNLOAD_URL = 'https://github.com/robertherbaugh/kudurru/releases';
/** What each system needs, and what the previews cannot do. */
export const AGENT_DOCS_URL = 'https://docs.kudurru.io/deploy/device-agent/#install';
/** The files there with the checksums: of the programs for macOS and Linux, and of the
 * installers for Windows (.goreleaser.yaml, hack/agent-installers.sh). */
export const CHECKSUMS_FILE = 'checksums.txt';
export const INSTALLER_CHECKSUMS_FILE = 'checksums-installers.txt';

/** Whether Windows trusts the installers of this release. The server decides it
 * (ee/devices/installers.go) and names the file accordingly. */
export function installersSigned(commands: { msi: string }): boolean {
  return !commands.msi.includes('_unsigned.msi');
}
