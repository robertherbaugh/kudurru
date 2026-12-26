// The device number of a license on every path of the portal
// (dev-docs/device-agent.md 10.1): issue, renewal, change, import and the
// approval of a personal request, through the real router and Postgres. A
// paid license takes, keeps, changes and drops a number, which its keys
// carry; a personal license takes none anywhere, its key says nothing
// about devices, and a number that got into its row by hand is never
// signed. The rules alone are in devices-policy.test.ts, the Order Form's
// part in orderForms.test.ts.
import { afterAll, beforeAll, expect, test } from 'bun:test';
import type { Attestation, LicenseDetail } from '../../shared/api';
import { addDays, expFor, todayUtc } from '../../shared/dates';
import { handlers } from '../api';
import { base64url, encodeHeader, importSigningKey, verify } from '../licensing/jws';
import { loadSigning } from '../licensing/keyring';
import type { SigningState } from '../licensing/types';
import { containsToken, silentLogger } from '../log';
import { MemoryMailer } from '../mail/memory';
import { requestPersonalKey } from '../services/personal';
import { inTransaction, publicActor } from '../services/types';
import { callJson, makeTestApp, type TestApp } from './call';
import { describeDb, hasDb, settle, useTestDb as fileDatabase } from './db';
import { createCustomer, createUser, GOLDEN, setSettings, signInAs, testConfig, type TestSession, type TestUser } from './fixtures';

// One fresh database for this file (useTestDb, renamed: it is not a React hook).
const t = fileDatabase();
let app: TestApp;
let signing: SigningState;
let admin: TestSession;

const inDays = (n: number): string => addDays(todayUtc(), n);
const PERSONAL_REFUSAL = 'A personal key always covers 100 managed devices and carries no device number.';

beforeAll(async () => {
  if (!hasDb) return;
  // Every request for a personal key waits for an approval.
  await setSettings(t.db, { personalAutoApprove: false });
  signing = await loadSigning(testConfig(), silentLogger);
  app = makeTestApp({ handlers, db: t.db, signing });
  admin = await signInAs(t.db, await createUser(t.db, { roles: ['license_admin'], name: 'Ada Admin' }));
});
afterAll(async () => {
  await app?.close();
});

let n = 0;
const addr = (tag: string): string => `${tag}-${++n}-${process.pid}@devices.example`;

/** The payload of a key exactly as signed. */
const payloadOf = (token: string): string => Buffer.from(token.split('.')[1]!, 'base64url').toString('utf8');

/** The claims of a license's current key, checked against the portal's own key. */
async function claimsOf(l: LicenseDetail) {
  return (await verify(l.currentKey.token, signing.keyring)).claims;
}

async function auditOf(id: string): Promise<{ action: string; details: Record<string, unknown> }[]> {
  return t.db<{ action: string; details: Record<string, unknown> }[]>`select action, details from audit_events where target_id = ${id} order by id`;
}

async function issue(extra: Record<string, unknown>) {
  const c = await createCustomer(t.db);
  return callJson(app, 'licenseIssue', { as: admin, body: { customerId: c.id, licensee: 'Example GmbH', plan: 'enterprise', nodes: 5, features: null, expiresOn: inDays(90), ...extra } });
}

/** A key signed by the golden (trusted) key with this payload text: what someone could have made with licensegen. */
async function signed(payload: string): Promise<string> {
  const key = await importSigningKey(new Uint8Array(Buffer.from(GOLDEN.seed, 'base64')));
  const input = `${base64url(encodeHeader(GOLDEN.kid))}.${base64url(payload)}`;
  return `${input}.${base64url(new Uint8Array(await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(input))))}`;
}

async function importKey(payload: string) {
  const c = await createCustomer(t.db);
  return callJson(app, 'licenseImport', { as: admin, body: { token: await signed(payload), customerId: c.id } });
}

const future = Math.floor(Date.now() / 1000) + 200 * 86_400;

/** A request that waits for approval, as the public form makes it. */
async function pending(email: string): Promise<string> {
  const attestation: Attestation = { source: 'kudurru.io form', at: new Date().toISOString(), email };
  const r = await inTransaction(
    { db: t.db, config: testConfig(), log: silentLogger, signing, mailer: new MemoryMailer() },
    publicActor(email, { ip: null, userAgent: null }),
    (s) => requestPersonalKey(s, { name: 'Homelab Hank', email, use: 'homelab', attestation, source: 'web', requestedBy: null }),
  );
  return r.requestId!;
}

describeDb('a license with a device number', () => {
  let lic: LicenseDetail;

  test('issue: in the row, the key, the answers, the audit and the log; the token in neither of the last two', async () => {
    app.log.clear();
    const res = await issue({ devices: 40 });
    expect(res.status).toBe(200);
    lic = res.body;
    expect(lic.devices).toBe(40);
    expect((await claimsOf(lic)).devices).toBe(40);
    // Between nodes and what follows, as the node's struct has it.
    expect(payloadOf(lic.currentKey.token)).toContain('"nodes":5,"devices":40,"iat":');
    expect((await t.db<{ devices: number }[]>`select devices from licenses where id = ${lic.id}`)[0]!.devices).toBe(40);
    const listed = (await callJson(app, 'licensesList', { as: admin })).body.items.find((l) => l.id === lic.id)!;
    expect(listed.devices).toBe(40);
    const issued = (await auditOf(lic.id)).find((e) => e.action === 'license.issued')!;
    expect(issued.details.devices).toBe(40);
    const line = app.log.find('license key signed').at(-1)!;
    expect(line).toMatchObject({ jti: lic.id, plan: 'enterprise', nodes: 5, devices: 40 });
    expect(containsToken(app.log.text())).toBe(false);
    expect(containsToken(JSON.stringify(await auditOf(lic.id)))).toBe(false);
  });

  test('renewal keeps it, and a renewal that names one is refused', async () => {
    for (const devices of [0, 40, 50]) {
      const named = await callJson(app, 'licenseRenew', { as: admin, params: { id: lic.id }, body: { expiresOn: inDays(120), devices } });
      expect(named.status).toBe(400);
      expect(named.error?.fields).toEqual(['devices']);
    }
    const res = await callJson(app, 'licenseRenew', { as: admin, params: { id: lic.id }, body: { expiresOn: inDays(120) } });
    expect(res.status).toBe(200);
    expect(res.body.devices).toBe(40);
    expect((await claimsOf(res.body)).devices).toBe(40);
  });

  test('change: set, removed with null, left alone when absent, audited with both values', async () => {
    const change = (body: Record<string, unknown>) => callJson(app, 'licenseChange', { as: admin, params: { id: lic.id }, body });
    const more = await change({ devices: 250 });
    expect(more.body.devices).toBe(250);
    expect((await claimsOf(more.body)).devices).toBe(250);
    expect((await auditOf(lic.id)).at(-1)).toMatchObject({ action: 'license.changed', details: { changes: { devices: { from: 40, to: 250 } } } });

    const other = await change({ nodes: 6 });
    expect(other.body).toMatchObject({ nodes: 6, devices: 250 });

    // A feature list has to name the module while there is a number.
    const list = await change({ features: ['oidc'] });
    expect(list.status).toBe(400);
    expect(list.error?.fields).toEqual(['features']);
    expect((await change({ features: ['oidc', 'devices'] })).body).toMatchObject({ devices: 250, features: ['oidc', 'devices'] });
    const alone = await change({ devices: null });
    expect(alone.status).toBe(400);
    expect(alone.error?.fields).toEqual(['devices']);

    const none = await change({ devices: null, features: null });
    expect(none.body.devices).toBeNull();
    expect(payloadOf(none.body.currentKey.token)).not.toContain('devices');
    expect((await auditOf(lic.id)).at(-1)!.details.changes).toMatchObject({ devices: { from: 250, to: null } });
  });

  test.each([
    ['nothing', 0],
    ['a negative number', -1],
    ['part of a device', 1.5],
    ['more than the portal stores', 100_001],
    ['text', '40'],
  ])('refuses %s as the number', async (_label, devices) => {
    const res = await issue({ devices });
    expect(res.status).toBe(400);
    expect(res.error?.fields).toEqual(['devices']);
  });

  test('without a number the key names none, and the answer says null', async () => {
    for (const extra of [{}, { devices: null }]) {
      const res = await issue(extra);
      expect(res.body.devices).toBeNull();
      expect(payloadOf(res.body.currentKey.token)).not.toContain('devices');
    }
  });

  test('the customer sees it, and the key mail states it', async () => {
    const email = addr('paid');
    const user = await createUser(t.db, { roles: ['customer'], email });
    const c = await createCustomer(t.db, { members: [{ email, userId: user.id }], contactEmail: email });
    app.mailer.clear();
    const res = await callJson(app, 'licenseIssue', { as: admin, body: { customerId: c.id, licensee: 'Example GmbH', plan: 'business', nodes: 5, devices: 2500, features: null, expiresOn: inDays(90), emailCustomer: true } });
    expect(res.status).toBe(200);
    expect(app.mailer.to(email)[0]!.text).toContain('Devices:     Up to 2,500\n');
    const contact = await signInAs(t.db, user);
    expect((await callJson(app, 'myLicenses', { as: contact })).body.items[0]!.devices).toBe(2500);
    expect((await callJson(app, 'myLicense', { as: contact, params: { id: res.body.id } })).body.devices).toBe(2500);
  });
});

describeDb('a personal license takes no device number', () => {
  const personal = { plan: 'personal', nodes: 3, licensee: 'Homelab Hank' };

  test('issue: refused whatever the number is; without one the key is byte for byte what it was before devices', async () => {
    for (const devices of [1, 5, 100, 250]) {
      const res = await issue({ ...personal, devices });
      expect(res.status).toBe(400);
      expect(res.error).toMatchObject({ message: PERSONAL_REFUSAL, fields: ['devices'] });
    }
    const ok = await issue({ ...personal, devices: null });
    expect(ok.status).toBe(200);
    expect(ok.body.devices).toBeNull();
    const { iat, exp } = await claimsOf(ok.body);
    expect(payloadOf(ok.body.currentKey.token)).toBe(`{"jti":"${ok.body.id}","iss":"kudurru","sub":"Homelab Hank","plan":"personal","nodes":3,"iat":${iat},"exp":${exp}}`);
  });

  test('change: no number for it, and a paid license keeps none on its way to personal', async () => {
    const lic = (await issue(personal)).body;
    const set = await callJson(app, 'licenseChange', { as: admin, params: { id: lic.id }, body: { devices: 250 } });
    expect(set.status).toBe(400);
    expect(set.error).toMatchObject({ message: PERSONAL_REFUSAL, fields: ['devices'] });

    const paid = (await issue({ devices: 40, nodes: 3 })).body;
    const kept = await callJson(app, 'licenseChange', { as: admin, params: { id: paid.id }, body: { plan: 'personal' } });
    expect(kept.status).toBe(400);
    expect(kept.error?.fields).toEqual(['devices']);
    const cleared = await callJson(app, 'licenseChange', { as: admin, params: { id: paid.id }, body: { plan: 'personal', devices: null } });
    expect(cleared.status).toBe(200);
    expect(cleared.body).toMatchObject({ plan: 'personal', devices: null });
    expect(payloadOf(cleared.body.currentKey.token)).not.toContain('devices');
  });

  test('renewal and approval: a body that names a number is refused, not ignored', async () => {
    const lic = (await issue({ ...personal, expiresOn: inDays(20) })).body;
    const renew = await callJson(app, 'licenseRenew', { as: admin, params: { id: lic.id }, body: { expiresOn: inDays(100), devices: 250 } });
    expect(renew.status).toBe(400);
    expect(renew.error?.fields).toEqual(['devices']);

    const id = await pending(addr('approve'));
    const named = await callJson(app, 'requestApprove', { as: admin, params: { id }, body: { devices: 250 } });
    expect(named.status).toBe(400);
    expect(named.error?.fields).toEqual(['devices']);
    // The request is still open, and approving it signs a key without a number.
    const ok = await callJson(app, 'requestApprove', { as: admin, params: { id }, body: {} });
    expect(ok.status).toBe(200);
    expect(ok.body.license.devices).toBeNull();
    expect(payloadOf(ok.body.license.currentKey.token)).not.toContain('devices');
  });

  // The other bodies that lead to a personal key. None of them signs a number, so a number in one is refused as well.
  test('the approval link, self-service renewal, both request forms and the import body: a number is refused, not ignored', async () => {
    const email = addr('paths');
    const user = await createUser(t.db, { roles: ['customer'], email });
    const owner = await signInAs(t.db, user);
    const c = await createCustomer(t.db, { kind: 'person', members: [{ email, userId: user.id }], contactEmail: email });
    const lic = (await callJson(app, 'licenseIssue', { as: admin, body: { ...personal, customerId: c.id, features: null, expiresOn: inDays(20) } })).body;
    const asked = await callJson(app, 'myLicenseRenew', { as: owner, params: { id: lic.id }, body: { noncommercial: true } });
    expect(asked.status).toBe(200);
    const link = /\/approve\?token=([A-Za-z0-9_-]{43})/.exec(app.mailer.to('admin@example.org').at(-1)!.text)![1]!;

    const token = await signed(`{"jti":"lic_dev_body","iss":"kudurru","sub":"Hank","plan":"personal","nodes":3,"iat":1700000000,"exp":${future}}`);
    for (const devices of [1, 100, 250, 0, '250']) {
      for (const [path, res] of [
        ['approvalDecide', await callJson(app, 'approvalDecide', { body: { token: link, decision: 'approve', devices } })],
        ['myLicenseRenew', await callJson(app, 'myLicenseRenew', { as: owner, params: { id: lic.id }, body: { noncommercial: true, devices } })],
        ['myRequestCreate', await callJson(app, 'myRequestCreate', { as: owner, body: { name: 'Hank', use: 'homelab', noncommercial: true, devices } })],
        ['publicKeyRequest', await callJson(app, 'publicKeyRequest', { body: { name: 'Hank', email: addr('form'), use: 'homelab', noncommercial: true, website: '', devices } })],
        ['licenseImport', await callJson(app, 'licenseImport', { as: admin, body: { token, customerId: c.id, devices } })],
      ] as const) {
        expect({ path, devices, status: res.status, fields: res.error?.fields }).toEqual({ path, devices, status: 400, fields: ['devices'] });
      }
    }
    // Nothing was decided or signed by any of them.
    expect((await callJson(app, 'licenseGet', { as: admin, params: { id: lic.id } })).body.keys).toHaveLength(1);
    const ok = await callJson(app, 'approvalDecide', { body: { token: link, decision: 'approve' } });
    expect(ok.body).toMatchObject({ status: 'approved', licenseId: lic.id, outcome: 'renewed' });
  });

  test('import: a personal key that names a number is refused, from 1 up; without one it comes in as signed', async () => {
    for (const devices of [1, 5, 100, 250, 2_147_483_648]) {
      const res = await importKey(`{"jti":"lic_dev_p${devices}","iss":"kudurru","sub":"Hank","plan":"personal","nodes":3,"devices":${devices},"iat":1700000000,"exp":${future}}`);
      expect(res.status).toBe(400);
      expect(res.error).toMatchObject({ message: `${PERSONAL_REFUSAL} This key names ${devices}.`, fields: ['token'] });
    }
    expect(await t.db`select 1 from licenses where id like 'lic_dev_p%'`).toHaveLength(0);

    const plain = await importKey(`{"jti":"lic_dev_plain","iss":"kudurru","sub":"Hank","plan":"personal","nodes":3,"iat":1700000000,"exp":${future}}`);
    expect(plain.body).toMatchObject({ plan: 'personal', devices: null, features: null });
    // The node ignores the list for devices; the portal keeps it as signed.
    const listed = await importKey(`{"jti":"lic_dev_listed","iss":"kudurru","sub":"Hank","plan":"personal","nodes":3,"features":["oidc"],"iat":1700000000,"exp":${future}}`);
    expect(listed.body).toMatchObject({ plan: 'personal', devices: null, features: ['oidc'] });
  });

  // The database refuses such a row too; this is what holds should the check ever be gone.
  test('a number in the row, written by hand: refused by the database, and never signed without its check', async () => {
    const email = addr('byhand');
    const user: TestUser = await createUser(t.db, { roles: ['customer'], email });
    const first = await pending(email);
    const lic = (await callJson(app, 'requestApprove', { as: admin, params: { id: first }, body: {} })).body.license;
    await t.db`update customer_members set user_id = ${user.id}, linked_at = now() where email = ${email}`;
    const soon = new Date(expFor(inDays(20)) * 1000);
    await t.db`update licenses set expires_at = ${soon} where id = ${lic.id}`;
    await t.db`update license_keys set expires_at = ${soon} where license_id = ${lic.id}`;
    const owner = await signInAs(t.db, user);
    // It could be renewed by its owner and by approving a new request.
    expect((await callJson(app, 'myLicense', { as: owner, params: { id: lic.id } })).body.renewal).not.toBeNull();
    const second = await pending(email);

    await expect(settle(t.db`update licenses set devices = 250 where id = ${lic.id}`)).rejects.toMatchObject({ errno: '23514', constraint: 'licenses_personal_devices_check' });
    await t.db`alter table licenses drop constraint licenses_personal_devices_check`;
    try {
      await t.db`update licenses set devices = 250 where id = ${lic.id}`;
      const renew = await callJson(app, 'licenseRenew', { as: admin, params: { id: lic.id }, body: { expiresOn: inDays(100) } });
      expect(renew.status).toBe(400);
      expect(renew.error).toMatchObject({ message: PERSONAL_REFUSAL, fields: ['devices'] });
      const approve = await callJson(app, 'requestApprove', { as: admin, params: { id: second }, body: {} });
      expect(approve.status).toBe(400);
      expect(approve.error?.message).toBe(PERSONAL_REFUSAL);
      expect((await callJson(app, 'myLicense', { as: owner, params: { id: lic.id } })).body.renewal).toBeNull();
      expect((await callJson(app, 'myLicenseRenew', { as: owner, params: { id: lic.id }, body: { noncommercial: true } })).status).not.toBe(200);
      expect(await t.db`select 1 from license_keys where license_id = ${lic.id}`).toHaveLength(1);
      // The way out: a change that takes the number away.
      const fixed = await callJson(app, 'licenseChange', { as: admin, params: { id: lic.id }, body: { devices: null } });
      expect(fixed.status).toBe(200);
      expect(payloadOf(fixed.body.currentKey.token)).not.toContain('devices');
    } finally {
      await t.db`update licenses set devices = null where plan = 'personal'`;
      await t.db`alter table licenses add constraint licenses_personal_devices_check check (plan <> 'personal' or devices is null)`;
    }
  });
});

describeDb('import of a key with a device number', () => {
  test('the number and the token are kept as signed, and audited', async () => {
    const res = await importKey(`{"jti":"lic_dev_paid","iss":"kudurru","sub":"Old Co","plan":"enterprise","nodes":4,"devices":2500,"features":["devices","edge"],"iat":1700000000,"exp":${future}}`);
    expect(res.status).toBe(200);
    expect(res.body).toMatchObject({ devices: 2500, features: ['devices', 'edge'], source: 'import' });
    expect((await auditOf('lic_dev_paid'))[0]).toMatchObject({ action: 'license.imported', details: { devices: 2500 } });
    const renew = await callJson(app, 'licenseRenew', { as: admin, params: { id: 'lic_dev_paid' }, body: { expiresOn: inDays(300) } });
    expect(renew.body.devices).toBe(2500);
  });

  // The node gives such a key no devices; the portal keeps what was signed and signs no copy of it.
  test('a number without the module is a record as signed; only Change can sign it again', async () => {
    const res = await importKey(`{"jti":"lic_dev_odd","iss":"kudurru","sub":"Old Co","plan":"enterprise","nodes":4,"devices":40,"features":["oidc"],"iat":1700000000,"exp":${future}}`);
    expect(res.status).toBe(200);
    expect(res.body).toMatchObject({ devices: 40, features: ['oidc'] });
    const renew = await callJson(app, 'licenseRenew', { as: admin, params: { id: 'lic_dev_odd' }, body: { expiresOn: inDays(300) } });
    expect(renew.status).toBe(400);
    expect(renew.error?.fields).toEqual(['features']);
    const change = await callJson(app, 'licenseChange', { as: admin, params: { id: 'lic_dev_odd' }, body: { features: ['oidc', 'devices'] } });
    expect(change.status).toBe(200);
    expect(change.body.devices).toBe(40);
  });

  test('more than the portal stores is refused with the numbers', async () => {
    const res = await importKey(`{"jti":"lic_dev_many","iss":"kudurru","sub":"Old Co","plan":"enterprise","nodes":4,"devices":100001,"iat":1700000000,"exp":${future}}`);
    expect(res.status).toBe(400);
    expect(res.error).toMatchObject({ message: 'The key allows 100001 managed devices; the portal stores at most 100000.', fields: ['token'] });
  });
});
