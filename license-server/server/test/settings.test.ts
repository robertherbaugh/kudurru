// The portal's settings (PATCH /api/v1/settings, services/settings.ts,
// migration 0008): only a superadmin changes them, with a body checked field
// by field; the audit event has what changed, from and to, and a change of
// nothing leaves no trace; changes at the same time follow one another; who
// changed them last survives their deletion; and a change counts from the
// next request on, for the kudurru.io form, the portal and the catalog,
// without deciding what already waits.
import { afterAll, beforeAll, beforeEach, expect, test } from 'bun:test';
import { handlers } from '../api';
import { loadSigning } from '../licensing/keyring';
import { silentLogger } from '../log';
import { callJson, makeTestApp, type TestApp } from './call';
import { describeDb, hasDb, useTestDb as fileDatabase } from './db';
import { createUser, setSettings, signInAs, testConfig, type TestSession, type TestUser } from './fixtures';

// One fresh database for this file (useTestDb, renamed: it is not a React hook).
const t = fileDatabase();
let app: TestApp;
let superadmin: TestUser;
let as: TestSession;
/** The app's clock; null: the real time. */
let now: Date | null = null;

beforeAll(async () => {
  if (!hasDb) return;
  app = makeTestApp({ handlers, db: t.db, signing: await loadSigning(testConfig(), silentLogger), clock: () => now ?? new Date() });
  superadmin = await createUser(t.db, { roles: ['superadmin'], name: 'Sue Super', email: 'sue@settings.example' });
  as = await signInAs(t.db, superadmin);
});
afterAll(async () => {
  await app?.close();
});
beforeEach(async () => {
  now = null;
  if (hasDb) await setSettings(t.db, {});
});

const patch = (body: unknown, session: TestSession | null = as) => callJson(app, 'settingsUpdate', { as: session, body });
const current = async () => (await callJson(app, 'system', { as })).body.settings;

interface Event {
  actor_id: string | null;
  actor_label: string;
  target_type: string;
  target_id: string;
  details: Record<string, { from: unknown; to: unknown }>;
}
/** The settings.updated events since the event id `since`, oldest first. */
async function events(since: string): Promise<Event[]> {
  return [...(await t.db<Event[]>`select actor_id, actor_label, target_type, target_id, details from audit_events where action = 'settings.updated' and id > ${since}::bigint order by id`)];
}
const lastEvent = async (): Promise<string> => (await t.db<{ id: string }[]>`select coalesce(max(id), 0)::text as id from audit_events`)[0]!.id;

describeDb('PATCH /api/v1/settings', () => {
  test('only a superadmin: a license admin and a customer are refused with the missing permission, and nothing changes', async () => {
    const since = await lastEvent();
    for (const role of ['license_admin', 'customer'] as const) {
      const res = await patch({ personalAutoApprove: false }, await signInAs(t.db, await createUser(t.db, { roles: [role] })));
      expect(res.status).toBe(403);
      expect(res.error?.hint).toEqual({ missing: 'settings.write' });
    }
    expect((await patch({ personalAutoApprove: false }, null)).status).toBe(401);
    expect((await current()).personalAutoApprove).toBe(true);
    expect(await events(since)).toEqual([]);
    // Reading them comes with the System page.
    const admin = await signInAs(t.db, await createUser(t.db, { roles: ['license_admin'] }));
    expect((await callJson(app, 'system', { as: admin })).body.settings).toMatchObject({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 50 });
  });

  const both = ['personalAutoApprove', 'personalAutoApproveMaxPerDay'];
  test.each<[string, unknown, string[] | undefined]>([
    ['nothing', {}, both],
    ['not an object (no field to name)', [], undefined],
    ['an unknown setting', { personalAutoApproveMax: 5 }, ['personalAutoApproveMax']],
    ['an unknown setting next to a good one', { personalAutoApprove: false, updatedAt: null }, ['updatedAt']],
    ['a name every object has', { constructor: 1 }, ['constructor']],
    ['a string for the switch', { personalAutoApprove: 'false' }, ['personalAutoApprove']],
    ['null for the switch', { personalAutoApprove: null }, ['personalAutoApprove']],
    ['a string for the number', { personalAutoApproveMaxPerDay: '5' }, ['personalAutoApproveMaxPerDay']],
    ['a fraction', { personalAutoApproveMaxPerDay: 1.5 }, ['personalAutoApproveMaxPerDay']],
    ['a negative number', { personalAutoApproveMaxPerDay: -1 }, ['personalAutoApproveMaxPerDay']],
    ['a number above 1000000', { personalAutoApprove: false, personalAutoApproveMaxPerDay: 1_000_001 }, ['personalAutoApproveMaxPerDay']],
  ])('400 invalid, naming the field: %s', async (_name, body, fields) => {
    const since = await lastEvent();
    const res = await patch(body);
    expect(res.status).toBe(400);
    expect(res.error?.key).toBe('invalid');
    expect(res.error?.fields).toEqual(fields);
    expect(await current()).toMatchObject({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 50 });
    expect(await events(since)).toEqual([]);
  });

  test('a change: the answer and the System page have it with who and when; the event has only what changed, from and to', async () => {
    const since = await lastEvent();
    const start = Date.now();
    now = new Date(start);
    const first = await patch({ personalAutoApproveMaxPerDay: 2 });
    expect(first.status).toBe(200);
    const by = { id: superadmin.id, label: 'Sue Super (sue@settings.example)' };
    expect(first.body).toEqual({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 2, updatedAt: now.toISOString(), updatedBy: by });
    expect(await current()).toEqual(first.body);

    // The next one starts from this one; the setting it repeats is not a change.
    now = new Date(start + 60_000);
    const second = await patch({ personalAutoApprove: false, personalAutoApproveMaxPerDay: 2 });
    expect(second.body).toEqual({ personalAutoApprove: false, personalAutoApproveMaxPerDay: 2, updatedAt: now.toISOString(), updatedBy: by });
    expect((await patch({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 0 })).body).toMatchObject({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 0 });
    const who = { actor_id: superadmin.id, actor_label: by.label, target_type: 'settings', target_id: 'portal' };
    expect(await events(since)).toEqual([
      { ...who, details: { personalAutoApproveMaxPerDay: { from: 50, to: 2 } } },
      { ...who, details: { personalAutoApprove: { from: true, to: false } } },
      { ...who, details: { personalAutoApprove: { from: false, to: true }, personalAutoApproveMaxPerDay: { from: 2, to: 0 } } },
    ]);
    // The audit API filters by the new target type.
    const listed = await callJson(app, 'auditList', { as, query: { targetType: 'settings' } });
    expect(listed.body.items[0]).toMatchObject({ action: 'settings.updated', targetType: 'settings' });
  });

  test('a change of nothing writes nothing: no event, and who changed them last, and when, stays', async () => {
    const before = (await patch({ personalAutoApproveMaxPerDay: 7 })).body;
    const since = await lastEvent();
    const other = await signInAs(t.db, await createUser(t.db, { roles: ['superadmin'] }));
    const res = await patch({ personalAutoApprove: true, personalAutoApproveMaxPerDay: 7 }, other);
    expect(res.status).toBe(200);
    expect(res.body).toEqual(before);
    expect(await current()).toEqual(before);
    expect(await events(since)).toEqual([]);
  });

  test('changes at the same time follow one another: each starts from what the one before left', async () => {
    const since = await lastEvent();
    await Promise.all([1, 2, 3, 4, 5, 6].map((max) => patch({ personalAutoApproveMaxPerDay: max })));
    const steps = (await events(since)).map((e) => e.details.personalAutoApproveMaxPerDay!);
    expect(steps).toHaveLength(6);
    expect(steps.map((s) => s.from)).toEqual([50, ...steps.slice(0, -1).map((s) => s.to)]);
    expect((await current()).personalAutoApproveMaxPerDay).toBe(steps.at(-1)!.to as number);
  });

  test('who changed them last keeps the label when the user is deleted', async () => {
    const leaving = await createUser(t.db, { roles: ['superadmin'], name: 'Lee Leaving', email: 'lee@settings.example' });
    await patch({ personalAutoApproveMaxPerDay: 9 }, await signInAs(t.db, leaving));
    expect((await current()).updatedBy).toEqual({ id: leaving.id, label: 'Lee Leaving (lee@settings.example)' });
    expect((await callJson(app, 'userDelete', { as, params: { id: leaving.id } })).status).toBe(204);
    expect(await current()).toMatchObject({ personalAutoApproveMaxPerDay: 9, updatedBy: { id: null, label: 'Lee Leaving (lee@settings.example)' } });
  });
});

describeDb('a change counts from the next request on', () => {
  let n = 0;
  const form = (email: string) => ({ name: 'Homelab Hank', email, use: 'homelab', noncommercial: true, website: '' });

  /** The form and its confirmation: the text of the confirmation mail and the outcome. */
  async function viaForm(): Promise<{ mail: string; outcome: string; email: string }> {
    await t.db`delete from public_key_requests`;
    const email = `form-${++n}@settings.example`;
    expect((await callJson(app, 'publicKeyRequest', { body: form(email) })).status).toBe(202);
    const mail = app.mailer.to(email)[0]!.text;
    const token = /\/verify\?token=([A-Za-z0-9_-]{43})/.exec(mail)![1]!;
    return { mail, outcome: (await callJson(app, 'publicKeyRequestVerify', { body: { token } })).body.outcome, email };
  }
  /** A new person's request in the portal. */
  async function viaPortal(): Promise<string> {
    const person = await signInAs(t.db, await createUser(t.db));
    return (await callJson(app, 'myRequestCreate', { as: person, body: { name: 'Portal Pat', use: 'homelab', noncommercial: true } })).body.outcome;
  }
  const approvalRequired = async () => (await callJson(app, 'catalog', { as: await signInAs(t.db, await createUser(t.db)) })).body.approvalRequired;

  test('the switch: the form, its mail, the portal and the catalog follow it; what already waits stays', async () => {
    expect(await approvalRequired()).toBe(false);
    const automatic = await viaForm();
    expect(automatic.outcome).toBe('issued');
    expect(automatic.mail).toContain('a few requests need a review first');
    expect(await viaPortal()).toBe('issued');

    await patch({ personalAutoApprove: false });
    expect(await approvalRequired()).toBe(true);
    const waiting = await viaForm();
    expect(waiting.outcome).toBe('pending_review');
    expect(waiting.mail).toContain('once an administrator approves it');
    expect(app.mailer.to(waiting.email).at(-1)!.text).toContain('An administrator approves every key before it is sent');
    expect(await viaPortal()).toBe('pending_review');

    await patch({ personalAutoApprove: true });
    expect(await approvalRequired()).toBe(false);
    expect((await viaForm()).outcome).toBe('issued');
    const request = (await t.db<{ status: string }[]>`select status from license_requests where requester_email = ${waiting.email}`)[0]!;
    expect(request.status).toBe('open');
  });

  test('the number of new keys a day', async () => {
    await patch({ personalAutoApproveMaxPerDay: 0 });
    expect((await viaForm()).outcome).toBe('pending_review');
    expect(await viaPortal()).toBe('pending_review');
    await patch({ personalAutoApproveMaxPerDay: 1_000_000 });
    expect((await viaForm()).outcome).toBe('issued');
    expect(await viaPortal()).toBe('issued');
  });
});
