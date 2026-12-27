// The licensed features as the dashboard describes them, and what the
// license banner says. The server (internal/license) decides; this file only
// words it. docs/architecture/licensing.md.
import { ApiError } from '../api/client';
import type { LicenseInfo } from '../api/types';
import { LOCKS, type SeatsLock } from './devices';
import { formatExact } from './format';

/** The edition's contact for free personal keys and commercial licenses. */
export const LICENSE_CONTACT = 'hello@kudurru.io';

/** The page that explains the license and how to get a key. */
export const LICENSE_PAGE_URL = 'https://kudurru.io/license';

/** Where the licensing rules for people are written down (docs, from LICENSING.md). */
export const LICENSING_URL = 'https://docs.kudurru.io/project/licensing/';

/** The license text itself, on the project's website (also in the docs). */
export const LICENSE_TEXT_URL = 'https://kudurru.io/license/text/';

/** The License page with the field for the key ready to type in. */
export const LICENSE_KEY_HREF = '/license?key=1';

export interface FeatureInfo {
  /** The license.Feature value in GET /license `features`. */
  key: string;
  label: string;
  /** What the key unlocks, in one sentence. */
  unlocks: string;
}

/** Every licensed feature (internal/license Features), in the order the page lists them. */
export const FEATURES: FeatureInfo[] = [
  { key: 'rbac', label: 'Roles and access control', unlocks: 'Role bindings, roles scoped to zones and Kubernetes RBAC. Without it the built-in administrator is the only role.' },
  { key: 'oidc', label: 'Single sign-on', unlocks: 'Sign-in and API tokens through OpenID Connect identity providers.' },
  { key: 'audit', label: 'Audit trail', unlocks: 'The Audit Log page, stored events, integrity verification and export. Audit log lines are always written.' },
  { key: 'longterm', label: 'Long-term statistics', unlocks: 'Statistics for periods older than 24 hours. They are collected either way.' },
  { key: 'requests', label: 'Unblock requests', unlocks: 'The request form on the block page and the Requests page. The block page itself is free.' },
  {
    key: 'devices',
    label: 'Managed devices',
    unlocks:
      'Enrolling laptops and desktops whose DNS stays on this server on any network. Needs a device number; a personal key covers 100 without one. Enrolled devices keep working without a key.',
  },
  { key: 'edge', label: 'High-availability edge', unlocks: 'The dnsdist and keepalived supervisors and the floating address.' },
  { key: 'branding', label: 'Custom branding', unlocks: 'Enterprise only: organization name, PNG logos, tab icon, and accent color on the dashboard, sign-in page, and block page.' },
  { key: 'integrations', label: 'Integrations', unlocks: 'The external-dns webhook and other integrations.' },
];

export function featureLabel(key: string): string {
  return FEATURES.find((f) => f.key === key)?.label ?? key;
}

/** Plan names as people read them. */
export function planLabel(plan: string | undefined): string {
  switch (plan) {
    case 'personal':
      return 'Personal / nonprofit (free)';
    case 'business':
      return 'Business';
    case 'enterprise':
      return 'Enterprise';
    case 'trial':
      return 'Trial';
    default:
      return plan ?? '';
  }
}

/** The effective nav plan; unavailable license data never implies a plan. */
export function navPlanLabel(license: LicenseInfo | undefined): string | undefined {
  if (!license) return undefined;
  switch (license.state) {
    case 'community':
    case 'expired':
    case 'invalid':
      return 'Community';
    case 'active':
    case 'grace':
      return license.plan === 'personal' ? 'Personal' : planLabel(license.plan) || undefined;
    default:
      return undefined;
  }
}

/** How a state reads in a badge or a sentence. */
export function stateLabel(state: string): string {
  switch (state) {
    case 'community':
      return 'No key';
    case 'active':
      return 'Active';
    case 'grace':
      return 'Expired, in grace period';
    case 'expired':
      return 'Expired';
    case 'invalid':
      return 'Invalid key';
    default:
      return state;
  }
}

/** The tone of a state: only states that need action are loud. */
export function stateTone(state: string): 'neutral' | 'success' | 'warning' | 'error' {
  switch (state) {
    case 'active':
      return 'success';
    case 'grace':
      return 'warning';
    case 'expired':
    case 'invalid':
      return 'error';
    default:
      return 'neutral';
  }
}

/** Whole days from now until `iso`; negative when it has passed. */
export function daysUntil(iso: string | undefined, now = Date.now()): number | undefined {
  if (!iso) return undefined;
  const t = Date.parse(iso);
  return Number.isNaN(t) ? undefined : Math.floor((t - now) / 86_400_000);
}

/** The key expires within this many days: the banner starts to say so. */
export const EXPIRY_WARNING_DAYS = 30;

export interface LicenseNotice {
  status: 'info' | 'warning' | 'error';
  title: string;
  description: string;
}

const DEVICES_OVER_LIMIT: LicenseNotice = {
  status: 'warning',
  title: 'More devices than the license allows',
  description: 'New devices cannot be enrolled until the number is back under the limit. Enrolled devices keep working.',
};

/**
 * What the banner above every page says about the license, or null when
 * there is nothing to act on. A node without a key is not nagged (it is a
 * supported way to run); a key that is invalid, expired, in grace, about to
 * expire, or a cluster over its limit is.
 */
export function licenseNotice(l: LicenseInfo | undefined, now = Date.now()): LicenseNotice | null {
  if (!l) return null;
  if (l.overLimit) {
    return {
      status: 'warning',
      title: 'More nodes than the license allows',
      description: `The cluster has ${l.nodesInUse} nodes and the license allows ${l.nodes}. Configuration changes through the API are refused until it is back under the limit. DNS is not affected.`,
    };
  }
  switch (l.state) {
    case 'invalid':
      return {
        status: 'error',
        title: 'The license key is invalid',
        description: `${l.error ?? 'It could not be verified.'} This node runs with the free limits until a valid key is in place. DNS is not affected.`,
      };
    case 'expired':
      return {
        status: 'error',
        title: 'The license key has expired',
        description: 'This node runs with the free limits until the key is renewed. DNS is not affected.',
      };
    case 'grace': {
      if (l.devicesOverLimit) return DEVICES_OVER_LIMIT;
      const left = daysUntil(l.graceEndsAt, now);
      return {
        status: 'warning',
        title: 'The license key has expired',
        description: `It keeps working for ${left !== undefined && left >= 0 ? `${left} more ${left === 1 ? 'day' : 'days'}` : 'a short grace period'}. Renew it to keep the licensed features.`,
      };
    }
    case 'active': {
      if (l.devicesOverLimit) return DEVICES_OVER_LIMIT;
      const left = daysUntil(l.expiresAt, now);
      if (left !== undefined && left <= EXPIRY_WARNING_DAYS) {
        return {
          status: 'info',
          title: 'The license key expires soon',
          description: `It expires in ${Math.max(left, 0)} ${left === 1 ? 'day' : 'days'}. Renew it to keep the licensed features.`,
        };
      }
      return null;
    }
    default:
      return null;
  }
}

/**
 * The license's policy limit on the License page. `policyLimit` is 0 for no
 * limit and 1 without a key (internal/license CommunityPolicies): the seeded
 * Policy "default" fills it.
 */
export function policyLimitLabel(limit: number): string {
  if (limit === 0) return 'no limit';
  return limit === 1 ? '1 (the default policy)' : `up to ${formatExact(limit)}`;
}

/**
 * What Policies says once no policy can be added: the license allows `limit`
 * and `names` exist. The server counts every policy, so without a key a node
 * normally keeps only the seeded "default"; one made by a file, or a key that
 * lapsed, can leave more than the limit, and those keep working.
 */
export function policyLimitNotice(limit: number, names: string[]): { title: string; description: string } {
  const keep = 'Existing policies keep working and stay editable. A license key lifts the limit.';
  if (names.length > limit) {
    const free = limit === 1 ? 'one policy' : `${formatExact(limit)} policies`;
    return { title: 'Without a valid license key no new policy can be created', description: `The free limit is ${free}. ${keep}` };
  }
  if (limit === 1) {
    const title = names[0] === 'default' ? 'Without a valid license key only the default policy is available' : 'Without a valid license key only one policy is available';
    return { title, description: keep };
  }
  return { title: `Without a valid license key at most ${formatExact(limit)} policies are available`, description: keep };
}

/** Managed devices on the License page: how many the license covers and how many are enrolled. */
export function deviceLimitLabel(l: Pick<LicenseInfo, 'devices' | 'devicesInUse'>): string {
  if (l.devices > 0) return `${formatExact(l.devicesInUse)} of ${formatExact(l.devices)}`;
  return l.devicesInUse > 0 ? `${formatExact(l.devicesInUse)} enrolled, none licensed` : 'None';
}

/**
 * Why no other device can be enrolled, or null. The first reason wins. Devices
 * that are enrolled keep working in every state (dev-docs/device-agent.md 10.3).
 */
export function enrollmentLock(l: LicenseInfo): SeatsLock | null {
  switch (l.state) {
    case 'community':
      return LOCKS.none;
    case 'expired':
      return LOCKS.expired;
    case 'invalid':
      return LOCKS.invalid;
  }
  if (!l.features.includes('devices') || l.devices === 0) return LOCKS.notIncluded;
  return l.devicesInUse >= l.devices ? LOCKS.full(l.devices) : null;
}

/** Why the server did not store a pasted key (PUT /license), under the field;
 * null for an error that has nothing to do with the key. */
export function licenseKeyError(err: unknown): string | null {
  if (!(err instanceof ApiError)) return null;
  const hint = typeof err.hint === 'string' ? ` ${sentence(err.hint)}` : '';
  if (err.status === 400) {
    // An expired key was pasted correctly; one that cannot be read often lacks a part.
    const cut = /signed token|signature/.test(err.message) ? ' Copy the whole key and paste it again.' : '';
    return `The key was not accepted. ${sentence(err.message.replace(/^key: /, ''))}${cut}`;
  }
  if (err.key === 'license_source_locked' || err.status === 501) return `${sentence(err.message)}${hint}`;
  return null;
}

function sentence(s: string): string {
  const t = s.trim().replace(/\.$/, '');
  return `${t.charAt(0).toUpperCase()}${t.slice(1)}.`;
}

/** A sentence for a feature that needs a key; `what` names the thing. */
export function lockedSentence(what: string): string {
  return `${what} needs a license key. A free personal/nonprofit key covers up to 3 nodes for eligible community use; business and government production requires an agreement.`;
}
