// ClientGroup.spec.devices as the group page edits it (dev-docs/device-agent.md
// 4.3): the defaults, the checks of api/v1alpha1 and internal/policy in words for
// the field, and the object to save. An absent field means its default, so a
// default is never written.
import type { DeviceTrustedNetwork, GroupDevices } from '../api/types';
import { cleanList } from '../components/fields/StringListField';
import type { EnumOption } from '../components/fields/EnumSelect';
import { parseDuration } from './format';

export type GroupDevicesDraft = Required<GroupDevices>;

export const GROUP_DEVICE_DEFAULTS: GroupDevicesDraft = {
  failMode: 'open',
  portalBypass: '5m',
  maxPause: '1h',
  strict: false,
  protected: false,
  internalDomains: [],
  trustedNetworks: [],
  updateChannel: 'stable',
  notice: '',
  privateZones: 'follow',
};

export const NOTICE_MAX = 500;
const MAX_DOMAINS = 100;
const MAX_NETWORKS = 20;

export const FAIL_MODES: EnumOption[] = [
  { value: 'open', label: "Use the network's DNS", help: 'The internet keeps working without filtering, and the laptop says so.' },
  { value: 'closed', label: 'Answer no names', help: 'Nothing is looked up past this server. Without a way to it, the laptop has no internet.' },
];

export const PRIVATE_ZONES: EnumOption[] = [
  { value: 'follow', label: 'Only from private addresses', help: 'Zones that are open to private addresses only refuse a device that asks from outside.' },
  { value: 'allow', label: 'From everywhere', help: 'Devices of this group may ask for these zones from outside too. Other access rules still apply.' },
];

export const UPDATE_CHANNELS: EnumOption[] = [
  { value: 'stable', label: 'Stable' },
  { value: 'beta', label: 'Beta' },
  { value: 'manual', label: 'Manual' },
];

export function groupDevicesDraft(d: GroupDevices | undefined): GroupDevicesDraft {
  return { ...GROUP_DEVICE_DEFAULTS, ...Object.fromEntries(Object.entries(d ?? {}).filter(([, v]) => v !== undefined && v !== null && v !== '')) };
}

const SUFFIX = /^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$/;
const SPKI = /^sha256\/[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$/;

export function internalDomainError(v: string): string | null {
  return v.length <= 254 && SUFFIX.test(v) ? null : 'A domain such as corp.example';
}

export interface NetworkErrors {
  name?: string;
  url?: string;
  spki?: string;
}

/** What is wrong with a trusted network, by field; `ownHosts` are the hosts of this server's own endpoints. */
export function trustedNetworkErrors(n: DeviceTrustedNetwork, ownHosts: string[] = []): NetworkErrors {
  const out: NetworkErrors = {};
  if (!n.name.trim() || n.name.length > 64) out.name = 'A name of up to 64 characters';
  if (!/^https:\/\/[^/?#@\s]+(\/[^?#\s]*)?$/.test(n.url)) out.url = 'An address such as https://intranet.corp.example';
  else {
    const host = URL.canParse(n.url) ? new URL(n.url).hostname.toLowerCase() : '';
    if (ownHosts.includes(host)) out.url = 'This is an address of this server. Name another host that answers only inside the network.';
  }
  if (!SPKI.test(n.spki)) out.spki = 'A pin such as sha256/…=, 44 characters after the slash';
  return out;
}

function boundsError(v: string, max: number, text: string): string | null {
  const s = parseDuration(v);
  if (Number.isNaN(s)) return 'A duration such as 5m or 1h';
  return s > max ? text : null;
}

export const portalBypassError = (v: string): string | null => boundsError(v, 30 * 60, 'At most 30 minutes');
export const maxPauseError = (v: string): string | null => boundsError(v, 24 * 3600, 'At most 24 hours');

/** The first problem of a draft, or null. */
export function groupDevicesError(d: GroupDevicesDraft, ownHosts: string[] = []): string | null {
  const domains = cleanList(d.internalDomains);
  const bad = domains.find(internalDomainError);
  if (bad) return `${bad} is not a domain`;
  if (domains.length > MAX_DOMAINS) return `At most ${MAX_DOMAINS} internal domains`;
  if (d.trustedNetworks.length > MAX_NETWORKS) return `At most ${MAX_NETWORKS} trusted networks`;
  if (d.trustedNetworks.some((n) => Object.keys(trustedNetworkErrors(n, ownHosts)).length)) return 'Complete the trusted networks';
  if (d.failMode === 'closed') {
    const e = portalBypassError(d.portalBypass);
    if (e) return `Sign-in pages: ${e}`;
  }
  const pause = maxPauseError(d.maxPause);
  if (pause) return `Longest pause: ${pause}`;
  if (d.notice.length > NOTICE_MAX) return `The notice has at most ${NOTICE_MAX} characters`;
  return null;
}

function same(a: unknown, b: unknown): boolean {
  if (typeof a === 'string' && typeof b === 'string' && a !== b) {
    const [x, y] = [parseDuration(a), parseDuration(b)];
    return !Number.isNaN(x) && x === y;
  }
  return JSON.stringify(a) === JSON.stringify(b);
}

/** The object to save; undefined when everything has its default. */
export function groupDevicesBody(d: GroupDevicesDraft): GroupDevices | undefined {
  const clean: GroupDevicesDraft = {
    ...d,
    internalDomains: [...new Set(cleanList(d.internalDomains))],
    trustedNetworks: d.trustedNetworks.map((n) => ({ name: n.name.trim(), url: n.url.trim(), spki: n.spki.trim() })),
    notice: d.notice.trim(),
  };
  const body = Object.fromEntries(Object.entries(clean).filter(([k, v]) => !same(v, GROUP_DEVICE_DEFAULTS[k as keyof GroupDevicesDraft])));
  return Object.keys(body).length ? body : undefined;
}
