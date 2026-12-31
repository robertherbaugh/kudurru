// How the portal words the wire's closed sets (shared/api.ts) that the
// catalog does not already label: customer kinds, sources, key reasons,
// request and Order Form states and review reasons, audit actions and
// targets. Plans,
// features, license states and roles are labeled in shared/catalog.ts and
// shared/permissions.ts; this file only adds what those leave out, so a
// page never prints a raw enum value.
import type { AuditAction, AuditTargetType, BusinessRequest, BusinessRequestStatus, CustomerKind, KeyReason, LicenseRequest, LicenseSource, MemberStatus, OrderFormStatus, PersonalOutcome, RequestSource, RequestStatus, ReviewReason } from '@shared/api';
import { BUSINESS_CONTACT, BUSINESS_EDITIONS, PERSONAL_DEVICES, PERSONAL_MAX_NODES } from '@shared/catalog';
import { formatExact } from '../ui/lib/format';
import { utcDay } from './dates';

/** The product name everywhere (design spec: never "license server"). */
export const PRODUCT_NAME = 'kudurru license portal';

/** The dev-mode banner's words (spec §7). */
export const DEV_BANNER = 'Development mode: keys are signed with a test key no kudurru release trusts';

/** What every personal key covers: "3 nodes and 100 managed devices". */
export const PERSONAL_COVERS = `${PERSONAL_MAX_NODES} nodes and ${PERSONAL_DEVICES} managed devices`;

/** What a business request asked for: "Enterprise, 12 nodes, 40 managed devices"; nothing about devices when the form left them open. */
export function askedInWords(r: Pick<BusinessRequest, 'edition' | 'nodes' | 'devices'>): string {
  const nodes = `${formatExact(r.nodes)} ${r.nodes === 1 ? 'node' : 'nodes'}`;
  const devices = r.devices === null ? [] : [r.devices === 0 ? 'no managed devices' : `${formatExact(r.devices)} managed ${r.devices === 1 ? 'device' : 'devices'}`];
  return [BUSINESS_EDITIONS[r.edition].label, nodes, ...devices].join(', ');
}

export const KIND_LABEL: Record<CustomerKind, string> = { person: 'Person', organization: 'Organization' };

/** The kinds as SelectField options, with what each means. */
export const KIND_OPTIONS: { value: CustomerKind; label: string; help: string }[] = [
  { value: 'organization', label: KIND_LABEL.organization, help: 'A company or another organization; any number of people can be members.' },
  { value: 'person', label: KIND_LABEL.person, help: 'One person, the kind personal keys go to.' },
];

export const SOURCE_LABEL: Record<LicenseSource, string> = {
  admin: 'Issued in the portal',
  web: 'kudurru.io form',
  portal: 'Requested in the portal',
  import: 'Imported key',
};

export const KEY_REASON_LABEL: Record<KeyReason, string> = { issue: 'Issued', renew: 'Renewed', change: 'Changed', import: 'Imported' };

export const MEMBER_STATUS_LABEL: Record<MemberStatus, string> = { invited: 'Invited', linked: 'Linked' };

export const REQUEST_STATUS_LABEL: Record<RequestStatus, string> = { open: 'Open', approved: 'Approved', rejected: 'Rejected', canceled: 'Canceled' };

export const BUSINESS_REQUEST_STATUS_LABEL: Record<BusinessRequestStatus, string> = { open: 'Open', issued: 'Issued', closed: 'Closed' };

/** Where an Order Form stands (README, "Order Forms"). */
export const ORDER_FORM_STATUS_LABEL: Record<OrderFormStatus, string> = {
  draft: 'Draft',
  sent: 'Sent for acceptance',
  accepted: 'Accepted, awaiting countersignature',
  executed: 'Executed',
  declined: 'Declined',
  void: 'Void',
};

/** The states in the order the Order Forms filter lists them. */
export const ORDER_FORM_STATUSES: readonly OrderFormStatus[] = ['draft', 'sent', 'accepted', 'executed', 'declined', 'void'];

export const REQUEST_SOURCE_LABEL: Record<RequestSource, string> = { web: 'kudurru.io form', portal: 'Portal' };

export const REVIEW_REASON_LABEL: Record<ReviewReason, string> = {
  auto_approve_off: 'Approval required',
  daily_cap: 'Daily automatic approvals used up',
  withdrawn_history: 'An earlier license was withdrawn',
  blocked: 'The email address is blocked',
  rejected_before: 'An earlier request was rejected',
};

/**
 * The rejection an admin should know of before deciding an open request:
 * when and by whom, and the note mailed then; null when there was none.
 * A request also waits after the rejection of another member of the
 * customer: then its own address has none to show.
 */
export function earlierRejectionWords(r: Pick<LicenseRequest, 'status' | 'reviewReason' | 'earlierRejection'>): { title: string; note: string | null } | null {
  const e = r.earlierRejection;
  if (e) return { title: `Earlier request rejected on ${utcDay(e.at)}${e.by ? ` by ${e.by.label}` : ''}`, note: e.note };
  return r.status === 'open' && r.reviewReason === 'rejected_before' ? { title: 'An earlier request of another member of this customer was rejected', note: null } : null;
}

/** The pending_review outcome, word for word (the /verify page, the portal's request and renewal dialogs). */
export const PENDING_TITLE = 'Your request is waiting for approval';
export const PENDING_BODY = 'Your key arrives by email once it is approved.';

/**
 * What a personal key request led to, as a title and a sentence: `portal`
 * for the portal's dialogs (the person is signed in), `web` for the /verify
 * page of the kudurru.io form, whose key mail carries the invite link that
 * adds the key to a portal account (signing in alone shows nothing while
 * MEMBER_AUTO_LINK is off). pending_review is the exception: the request
 * needs a review (every one does while automatic approval is off).
 */
export function outcomeWords(outcome: PersonalOutcome, email: string | null, source: RequestSource): { title: string; body: string } {
  const to = email ? ` to ${email}` : '';
  switch (outcome) {
    case 'issued':
      return {
        title: 'Your free personal key is ready',
        body:
          source === 'portal'
            ? `We mailed the key${to}. It is also on your licenses page.`
            : `We mailed the key${to}. If you are not in the license portal yet, the mail also has a link that adds the key to your account there.`,
      };
    case 'renewed':
      return { title: 'Your personal key was renewed', body: `We mailed the renewed key${to}. Install it on your nodes before the old one expires.` };
    case 'resent':
      return { title: 'You already have a personal key', body: `It is not due for renewal yet, so we mailed the current key again${to}.` };
    case 'pending_review':
      return { title: PENDING_TITLE, body: PENDING_BODY };
  }
}

export const AUDIT_ACTIONS: readonly AuditAction[] = [
  'auth.login',
  'auth.logout',
  'user.roles_changed',
  'user.disabled',
  'user.enabled',
  'user.sessions_revoked',
  'user.deleted',
  'customer.created',
  'customer.updated',
  'member.added',
  'member.reinvited',
  'member.removed',
  'member.linked',
  'license.issued',
  'license.renewed',
  'license.changed',
  'license.moved',
  'license.withdrawn',
  'license.imported',
  'license.key_emailed',
  'license.key_downloaded',
  'request.created',
  'request.approved',
  'request.rejected',
  'request.canceled',
  'public_request.received',
  'public_request.confirmed',
  'business_request.received',
  'business_request.issued',
  'business_request.closed',
  'order_form.created',
  'order_form.updated',
  'order_form.sent',
  'order_form.revised',
  'order_form.accepted',
  'order_form.declined',
  'order_form.countersigned',
  'order_form.voided',
  'order_form.licensed',
  'blocklist.added',
  'blocklist.removed',
  'settings.updated',
];

export const TARGET_LABEL: Record<AuditTargetType, string> = {
  user: 'User',
  customer: 'Customer',
  license: 'License',
  request: 'Request',
  public_request: 'Public request',
  business_request: 'Business request',
  order_form: 'Order Form',
  blocked_email: 'Blocked email',
  settings: 'Portal settings',
};

/** The portal page of an audit target, when it has one. */
export function targetHref(type: AuditTargetType, id: string): string | null {
  switch (type) {
    case 'user':
      return `/users/${encodeURIComponent(id)}`;
    case 'customer':
      return `/customers/${encodeURIComponent(id)}`;
    case 'license':
      return `/licenses/${encodeURIComponent(id)}`;
    case 'business_request':
      return '/requests?tab=business';
    case 'order_form':
      return `/orders/${encodeURIComponent(id)}`;
    case 'settings':
      return '/system';
    default:
      return null;
  }
}

/** The mailto for business changes and renewals of one license (spec §6: subject "kudurru commercial license <License ID>"). */
export function businessMailto(licenseId: string): string {
  return `mailto:${BUSINESS_CONTACT}?subject=${encodeURIComponent(`kudurru commercial license ${licenseId}`)}`;
}
