// The free personal key (design spec §6 "Personal keys"): one decision tree
// for the kudurru.io form (source web, after the mailed confirmation) and
// the portal (source portal, signed in with an IdP-verified email), and the
// portal's own renewal. With automatic approval, a setting of the portal
// (settings.ts) that is on by default, a key is signed and mailed here at
// once, and only the exceptions below wait for an admin's approval
// (requests.ts approveRequest, from the Requests page or the one-click link
// of the approvers' mail, approvals.ts). With the setting off nothing is
// signed here: every key, new or renewed, waits. requestPersonalKey, in
// order:
//
// 1. the email is blocked → an open request (review reason blocked);
// 2. the person customer (the oldest customer of kind person with a member
//    row for the email; never an organization) has a withdrawn license →
//    an open request (withdrawn_history);
// 3. the person customer holds an active personal license (the newest):
//    within RENEW_WINDOW_DAYS of its expiry, in grace or expired → renewed
//    at once to PERSONAL_TERM_DAYS after the later of today and the current
//    expiry, or an open request whose approval renews it when an earlier
//    request of the person, or of another member of their customer, was
//    rejected (rejected_before) or automatic approval is off
//    (auto_approve_off); otherwise the current key is mailed again
//    (resent; nothing is signed, so it never waits). A hand-signed import
//    whose terms break the personal policy is never renewed on its own: it
//    is sent again too (with a log line);
// 4. an earlier request was rejected (as in 3), automatic approval is off
//    or today's automatic keys reached the setting's number → an open
//    request (rejected_before, auto_approve_off, daily_cap);
// 5. otherwise the person customer is created when missing (member row for
//    the email: linked to the requesting user from the portal, an invite
//    link from the form) and a key is issued (personal, 3 nodes, every
//    feature, today + PERSONAL_TERM_DAYS) and mailed.
//
// An open request mails the requester ("waiting for approval") and every
// approver (approvals.ts notifyApprovers: the details, and a one-click
// approve link only for auto_approve_off and daily_cap). All of it runs in
// the caller's transaction under one advisory lock (so two requests cannot
// create two person customers or pass the daily cap together) with the
// customer and license rows locked; mail goes after the commit (a failure
// is logged; the key stays in the portal and an admin can email it again).
// At most one request per address is open: a second request while one
// waits is the same request (pending_review), and mails nobody. When the
// second one gets an automatic key instead (automatic approval was off
// before, or the daily cap was reached), the key answers the first one too:
// it is closed as approved by "automatic approval" (settleOpenRequest), so
// nobody approves a request that is answered and signs a second key.

import type { Attestation, PersonalRequestResult, PortalSettings, RequestSource, ReviewReason } from '../../shared/api';
import { PERSONAL_MAX_NODES, RENEW_WINDOW_DAYS } from '../../shared/catalog';
import { DAY_SECONDS, expiresOnOf, todayUtc } from '../../shared/dates';
import { newId } from '../db/ids';
import { maybeOne, toInt } from '../db/sql';
import { fail } from '../http/errors';
import { assertPolicy, isRenewable, personalExpiresOn, personalRenewal, type KeyTerms } from '../licensing/claims';
import { reviewWaitingMail } from '../mail/templates';
import { notifyApprovers, renewalTarget } from './approvals';
import { auditCtx } from './audit';
import { isBlocked } from './blocklist';
import { createCustomer, type CustomerRow } from './customers';
import {
  currentKey,
  insertLicense,
  licenseKeyMail,
  lockLicense,
  lockPersonalFlow,
  mailKeyAfterCommit,
  renewLicenseRow,
  termsOf,
  type LicenseRow,
} from './licenses';
import { ensureMember } from './members';
import { readSettings } from './settings';
import { actorColumns, requireSigner, type Actor, type ServiceCtx } from './types';

/** A personal key request, validated. */
export interface PersonalRequest {
  /** The licensee printed on the key (claims.ts licensee rules). */
  name: string;
  /** Normalized (trimmed, lower-case). */
  email: string;
  use: string;
  attestation: Attestation;
  source: RequestSource;
  /** The portal user who asked (source portal). */
  requestedBy?: string | null;
  /** The license an approval would renew (step 3, the portal's Renew): the mails word the request as a renewal. */
  renewalOf?: string;
}

/** The person customer of an address: the oldest customer of kind person with a member row for it (locked), or null. */
export async function lockPersonCustomer(ctx: Pick<ServiceCtx, 'tx'>, email: string): Promise<CustomerRow | null> {
  return maybeOne(
    await ctx.tx<CustomerRow[]>`
      select c.* from customers c
       where c.kind = 'person' and exists (select 1 from customer_members m where m.customer_id = c.id and m.email = ${email})
       order by c.created_at, c.id
       limit 1
       for update`,
  );
}

/** Whether any license of the customer is withdrawn. */
async function hasWithdrawnLicense(ctx: Pick<ServiceCtx, 'tx'>, customerId: string): Promise<boolean> {
  const rows = await ctx.tx<{ one: number }[]>`select 1 as one from licenses where customer_id = ${customerId} and status = 'withdrawn' limit 1`;
  return rows.length > 0;
}

/**
 * Whether the address has a withdrawn personal license outside any member
 * row: as the contact address of a person customer or the address on a
 * license's attestation. Removing a member after a withdraw must not
 * reopen automatic issue (spec §0.8).
 */
async function hasWithdrawnByEmail(ctx: Pick<ServiceCtx, 'tx'>, email: string): Promise<boolean> {
  const rows = await ctx.tx<{ one: number }[]>`
    select 1 as one from licenses l join customers c on c.id = l.customer_id
     where l.status = 'withdrawn' and (c.kind = 'person' or l.plan = 'personal')
       and (c.contact_email = ${email} or l.attestation->>'email' = ${email})
     limit 1`;
  return rows.length > 0;
}

/**
 * Steps 1 and 2 of the decision tree, shared with the portal renewal: why a
 * personal key for these addresses (and this person customer) needs a
 * person, or null.
 */
export async function personalReviewReason(ctx: Pick<ServiceCtx, 'tx'>, emails: readonly string[], customerId: string | null): Promise<ReviewReason | null> {
  for (const email of emails) if (await isBlocked(ctx.tx, email)) return 'blocked';
  if (customerId && (await hasWithdrawnLicense(ctx, customerId))) return 'withdrawn_history';
  for (const email of emails) if (await hasWithdrawnByEmail(ctx, email)) return 'withdrawn_history';
  return null;
}

/**
 * Whether an admin rejected a request of the address, or of another member
 * of the customer whose key it would be, and no personal key was signed for
 * the rejected address since. A key that was (the approval of a later
 * request, or an admin's issue or renewal) ends it: a personal license of a
 * customer with the address among its members, or with the address on its
 * attestation. Time does not. A key's issued_at has whole seconds (its iat),
 * so a key of the rejection's second counts as later.
 */
async function rejectedBefore(ctx: Pick<ServiceCtx, 'tx'>, email: string, customerId: string | null): Promise<boolean> {
  const rows = await ctx.tx<{ one: number }[]>`
    select 1 as one from license_requests r
     where r.status = 'rejected'
       and (r.requester_email = ${email}
            or r.requester_email in (select c.email from customer_members c where c.customer_id = ${customerId}))
       and not exists (
         select 1 from license_keys k join licenses l on l.id = k.license_id
          where l.plan = 'personal' and k.issued_at >= date_trunc('second', r.decided_at)
            and (l.attestation->>'email' = r.requester_email
                 or exists (select 1 from customer_members m where m.customer_id = l.customer_id and m.email = r.requester_email)))
     limit 1`;
  return rows.length > 0;
}

/**
 * Why a key that could be signed for this address (and its customer, when
 * there is one) now, new or renewed, waits for an admin all the same, or
 * null. The daily cap, for new keys only, comes after it. A request and the
 * portal's Renew ask the same question, so neither is a way around the other.
 */
async function waitReason(ctx: Pick<ServiceCtx, 'tx'>, settings: PortalSettings, email: string, customerId: string | null): Promise<ReviewReason | null> {
  if (await rejectedBefore(ctx, email, customerId)) return 'rejected_before';
  return settings.personalAutoApprove ? null : 'auto_approve_off';
}

/** The customer's newest active personal license, locked, or null. */
export async function lockNewestActivePersonal(ctx: Pick<ServiceCtx, 'tx'>, customerId: string): Promise<LicenseRow | null> {
  const row = maybeOne(
    await ctx.tx<{ id: string }[]>`
      select id from licenses where customer_id = ${customerId} and plan = 'personal' and status = 'active'
       order by created_at desc, id desc limit 1`,
  );
  return row ? lockLicense(ctx, row.id) : null;
}

/**
 * Personal keys issued today (UTC) without review: the licenses whose
 * license.issued audit event says autoApproved (step 5). Not told from the
 * requests: an automatic key may answer one that waited (settleOpenRequest).
 */
async function autoApprovedToday(ctx: ServiceCtx): Promise<number> {
  const midnight = new Date(`${todayUtc(ctx.now)}T00:00:00Z`);
  const rows = await ctx.tx<{ n: string }[]>`
    select count(*) as n from licenses l
     where l.created_at >= ${midnight}
       and exists (select 1 from audit_events a
                    where a.target_type = 'license' and a.target_id = l.id and a.action = 'license.issued' and a.details->>'autoApproved' = 'true')`;
  return toInt(rows[0]?.n);
}

/** Who decided a request that an automatic key answered. */
const AUTOMATIC_APPROVAL: Actor = { kind: 'system', label: 'automatic approval' };

/**
 * Closes the address's open request, if any, as approved with the key just
 * signed for it: it waited because automatic approval was off or the daily
 * cap was reached, and the person asked again. Without this an admin would find
 * a request that is answered already, and approving it would sign a second
 * key. The key mail of the caller tells the requester.
 */
async function settleOpenRequest(ctx: ServiceCtx, email: string, licenseId: string, keyId: string, outcome: 'issued' | 'renewed'): Promise<void> {
  const by = actorColumns(AUTOMATIC_APPROVAL);
  const rows = await ctx.tx<{ id: string }[]>`
    update license_requests set status = 'approved', decided_by = ${by.id}, decided_by_label = ${by.label}, decided_at = ${ctx.now},
           resulting_license_id = ${licenseId}, resulting_key_id = ${keyId}
     where requester_email = ${email} and status = 'open'
     returning id`;
  for (const r of rows) {
    await auditCtx({ ...ctx, actor: AUTOMATIC_APPROVAL }, { action: 'request.approved', targetType: 'request', targetId: r.id, details: { licenseId, keyId, outcome, autoApproved: true } });
  }
}

/** Opens a request that waits for an admin (or finds the one already open for the address) and mails the requester and the approvers. */
async function openRequest(ctx: ServiceCtx, settings: PortalSettings, req: PersonalRequest, reason: ReviewReason): Promise<PersonalRequestResult> {
  const id = newId('request');
  const inserted = await ctx.tx<{ id: string }[]>`
    insert into license_requests (id, kind, source, requested_by, requester_email, name, use_description, attestation, review_reason, status, created_at)
    values (${id}, 'personal', ${req.source}, ${req.requestedBy ?? null}, ${req.email}, ${req.name}, ${req.use}, ${req.attestation}, ${reason}, 'open', ${ctx.now})
    on conflict (requester_email) where status = 'open' do nothing
    returning id`;
  if (inserted.length === 0) {
    const open = maybeOne(await ctx.tx<{ id: string }[]>`select id from license_requests where requester_email = ${req.email} and status = 'open'`);
    if (!open) throw new Error('an open request vanished');
    ctx.log.info('personal request already waits for review', { requestId: open.id });
    return { outcome: 'pending_review', requestId: open.id };
  }
  await auditCtx(ctx, {
    action: 'request.created',
    targetType: 'request',
    targetId: id,
    details: { email: req.email, source: req.source, reviewReason: reason, ...(req.renewalOf ? { renewalOf: req.renewalOf } : {}) },
  });
  if (ctx.mailer.configured) {
    const waiting = reviewWaitingMail({ to: req.email, name: req.name, renewal: req.renewalOf !== undefined, approvalRequired: !settings.personalAutoApprove, publicUrl: ctx.config.publicUrl });
    ctx.afterCommit(() => ctx.mailer.send(waiting, ctx.log));
  }
  await notifyApprovers(ctx, { id, name: req.name, email: req.email, use: req.use, source: req.source, attestation: req.attestation, reason });
  return { outcome: 'pending_review', requestId: id };
}

/** The decision tree of spec §6 "Personal keys" (see the top of this file). */
export async function requestPersonalKey(ctx: ServiceCtx, req: PersonalRequest): Promise<PersonalRequestResult> {
  await lockPersonalFlow(ctx);
  const settings = await readSettings(ctx.tx);

  // 1. Blocked addresses always wait for a person. 2. So does a withdrawn
  // license in the person's history.
  const person = await lockPersonCustomer(ctx, req.email);
  const review = await personalReviewReason(ctx, [req.email], person?.id ?? null);
  if (review) return openRequest(ctx, settings, req, review);
  const waits = await waitReason(ctx, settings, req.email, person?.id ?? null);

  const linkUserId = req.source === 'portal' ? (req.requestedBy ?? null) : null;

  // 3. An active personal license: renew it in the window (at once, or
  // after an admin's approval when it waits), else send it again.
  if (person) {
    const license = await lockNewestActivePersonal(ctx, person.id);
    if (license) {
      const exp = Math.floor(license.expires_at.getTime() / 1000);
      const renewal = personalRenewal(termsOf(license), exp, ctx.now);
      if (renewal === null && isRenewable(exp, ctx.now)) {
        ctx.log.warn('personal renewal refused by the policy: the key is sent again', { licenseId: license.id });
      }
      if (renewal !== null && waits) return openRequest(ctx, settings, { ...req, renewalOf: license.id }, waits);
      if (renewal !== null) {
        requireSigner(ctx);
        const inviteUrl = await ensureMember(ctx, person.id, req.email, { linkUserId, invite: req.source === 'web' });
        const renewed = await renewLicenseRow(ctx, license, renewal, { via: req.source });
        await settleOpenRequest(ctx, req.email, license.id, renewed.key.id, 'renewed');
        mailKeyAfterCommit(ctx, licenseKeyMail(ctx, renewed.row, renewed.key.token, 'renewed', req.email, inviteUrl));
        return { outcome: 'renewed', licenseId: license.id };
      }
      const inviteUrl = await ensureMember(ctx, person.id, req.email, { linkUserId, invite: req.source === 'web' });
      const key = await currentKey(ctx.tx, license.id);
      if (ctx.mailer.configured) {
        await auditCtx(ctx, { action: 'license.key_emailed', targetType: 'license', targetId: license.id, details: { to: req.email, keyId: key.id, via: req.source } });
      }
      mailKeyAfterCommit(ctx, licenseKeyMail(ctx, license, key.token, 'resent', req.email, inviteUrl));
      return { outcome: 'resent', licenseId: license.id };
    }
  }

  // 4. It waits, or today's cap of automatic keys is reached: an admin decides.
  if (waits) return openRequest(ctx, settings, req, waits);
  if ((await autoApprovedToday(ctx)) >= settings.personalAutoApproveMaxPerDay) return openRequest(ctx, settings, req, 'daily_cap');

  // 5. Issue.
  requireSigner(ctx);
  const terms: KeyTerms = { licensee: req.name, plan: 'personal', nodes: PERSONAL_MAX_NODES, devices: null, features: null, expiresOn: personalExpiresOn(ctx.now) };
  assertPolicy(terms, ctx.now, (f) => (f === 'licensee' ? 'name' : f));
  const customer = person ?? (await createCustomer(ctx, { name: req.name, kind: 'person', contactEmail: req.email }));
  const inviteUrl = await ensureMember(ctx, customer.id, req.email, { linkUserId, invite: req.source === 'web' });
  const { row, key } = await insertLicense(ctx, {
    customerId: customer.id,
    terms,
    attestation: req.attestation,
    source: req.source,
    auditDetails: { autoApproved: true },
  });
  await settleOpenRequest(ctx, req.email, row.id, key.id, 'issued');
  mailKeyAfterCommit(ctx, licenseKeyMail(ctx, row, key.token, 'issued', req.email, inviteUrl));
  return { outcome: 'issued', licenseId: row.id };
}

/**
 * POST /me/licenses/:id/renew: the person renews their own personal key
 * (member of its customer, personal plan, active, within the renew window,
 * in grace or expired), with a fresh non-commercial certification, as step
 * 3 does: by default the key is renewed and mailed to `req.email` at once
 * (and closes the renewal request that waited for it, if any); after a
 * rejection (of this or another member address) or without automatic
 * approval it opens a request (rejected_before, auto_approve_off; name =
 * the licensee, use "Renewal of <license id>") whose approval renews this
 * license and mails the key. 404 for a license they cannot see; 409
 * conflict when it cannot be renewed here (blocked address, withdrawn
 * history, outside the window or the policy, or, when it would wait, a
 * license an approval would not renew).
 */
export async function renewMyLicense(ctx: ServiceCtx, licenseId: string, userId: string, req: Pick<PersonalRequest, 'email' | 'attestation'>): Promise<PersonalRequestResult> {
  const visible = maybeOne(
    await ctx.tx<{ id: string }[]>`
      select l.id from licenses l
       where l.id = ${licenseId}
         and exists (select 1 from customer_members m where m.customer_id = l.customer_id and m.user_id = ${userId})`,
  );
  if (!visible) fail('not_found', 'There is no such license.');
  await lockPersonalFlow(ctx);
  const settings = await readSettings(ctx.tx);
  const row = await lockLicense(ctx, licenseId);
  if (row.status === 'withdrawn') fail('license_withdrawn', 'This license is withdrawn and cannot be renewed.');
  if (row.plan !== 'personal') fail('conflict', 'Only free personal keys are renewed here. For a business license, write to us.');
  // The same review rules as a request (steps 1 and 2): a blocked address
  // or a withdrawn license in the history needs a person.
  const memberEmails = (await ctx.tx<{ email: string }[]>`select email from customer_members where customer_id = ${row.customer_id}`).map((m) => m.email);
  if (await personalReviewReason(ctx, [...memberEmails, req.email], row.customer_id)) {
    fail('conflict', 'This key cannot be renewed here. Write to us to renew it.');
  }
  const exp = Math.floor(row.expires_at.getTime() / 1000);
  if (!isRenewable(exp, ctx.now)) {
    // The first whole UTC day inside the window (it opens at exp - window).
    const from = expiresOnOf(exp - RENEW_WINDOW_DAYS * DAY_SECONDS + 1);
    fail('conflict', `This key can be renewed from ${from} (UTC), about ${RENEW_WINDOW_DAYS} days before it expires.`);
  }
  const renewal = personalRenewal(termsOf(row), exp, ctx.now);
  if (renewal === null) fail('conflict', 'This key does not match the rules of a free personal key, so it cannot be renewed here. Write to us to renew it.');
  const waits = await waitReason(ctx, settings, req.email, row.customer_id);
  if (waits) {
    // An approval renews the newest active personal license of the
    // address's person customer: ask only for a renewal it would carry out.
    if ((await renewalTarget(ctx.tx, req.email))?.licenseId !== row.id) fail('conflict', 'This key cannot be renewed here. Write to us to renew it.');
    return openRequest(ctx, settings, { name: row.licensee, email: req.email, use: `Renewal of ${row.id}`, attestation: req.attestation, source: 'portal', requestedBy: userId, renewalOf: row.id }, waits);
  }
  requireSigner(ctx);
  const renewed = await renewLicenseRow(ctx, row, renewal, { via: 'portal', attestedAt: req.attestation.at });
  // Only a request whose approval would have renewed this license.
  if ((await renewalTarget(ctx.tx, req.email))?.licenseId === row.id) await settleOpenRequest(ctx, req.email, row.id, renewed.key.id, 'renewed');
  mailKeyAfterCommit(ctx, licenseKeyMail(ctx, renewed.row, renewed.key.token, 'renewed', req.email));
  return { outcome: 'renewed', licenseId: row.id };
}
