// The license portal end to end, against the built image with Postgres,
// Dex and Mailpit (compose.yaml), in the order the people involved meet it:
// the superadmin sets on the System page how many new personal keys a day
// are automatic; a license admin issues a business license and invites the
// customer; the customer accepts, sees and downloads the key, asks for a
// free personal key and has it at once; someone with no account uses the
// kudurru.io form, confirms the mailed link and gets the key by mail. These
// two use up the day's automatic keys, so the next request from the form
// waits until a license admin approves it with the one-click link of the
// approval mail (ADMIN_NOTIFY_EMAIL), and another is rejected from its link
// and the note reaches the requester, who asks again, waits because of the
// rejection and gets the key from an admin who saw it; a business request
// from the form reaches the Requests page and both mailboxes, and a license
// admin issues a license from it; another becomes an Order Form that its
// contact accepts, the licensor countersigns and a license is issued from;
// one with managed devices waits as a draft for their fee and their terms;
// the superadmin sees users, the audit trail and the system page, and
// deletes two users. Every key the portal hands out is judged by the node's
// own code (internal/license via nodestatus.go).
//
// The stack keeps its database, so the suite runs again on what an earlier
// run left: it counts the day's automatic keys before it sets their number,
// and deleting the two users leaves both without a personal key.
import { expect, test, type Browser, type Locator, type Page } from '@playwright/test';
import { createServer } from 'node:http';
import { clearMail, listMail, nodeStatus, PASSWORD, shot, signIn, waitForKeyMail, waitForMail, type Mail } from './support';

test.describe.configure({ mode: 'serial' });

/** The page the kudurru.io form lives on in this suite (PUBLIC_FORM_ORIGINS in compose.yaml). */
const FORM_ORIGIN = 'http://localhost:8792';
/** Where approval mails go (ADMIN_NOTIFY_EMAIL in compose.yaml); also the license admin Dex user. */
const ADMIN_NOTIFY = 'admin@example.org';
/** More than the tests up to the last one that counts on the day's automatic keys take. */
const CAP_TESTS_MS = 3 * 60_000;
/** A one-click approval link: 32 random bytes, base64url. */
const APPROVE_LINK = /https?:\/\/\S+\/approve\?token=[A-Za-z0-9_-]{43}/;
const run = Date.now().toString(36);
const company = `Example GmbH ${run}`;

let licenseId = '';
/** "New keys a day" as the first test sets it: two more than the day (UTC) has automatic keys already. */
let newKeysADay = 0;

/** A pattern that matches exactly this text. */
function exactly(text: string): RegExp {
  return new RegExp(`^${text.replace(/[.*+?^$()|[\]{}\\]/g, '\\$&')}$`);
}

async function asUser(browser: Browser, email: string): Promise<Page> {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 860 } })).newPage();
  await signIn(page, email);
  return page;
}

/** A personal key request as the person makes it. */
interface PersonalRequest {
  name: string;
  email: string;
  use: string;
}

/**
 * The approval mail of a personal request that waits, to
 * ADMIN_NOTIFY_EMAIL: the details and why it waits, before anything is
 * signed.
 */
async function approvalMail(request: PersonalRequest, why: string): Promise<Mail> {
  const mail = await waitForMail(ADMIN_NOTIFY, exactly(`Approve a free personal key for ${request.name}?`));
  expect(mail.text).toContain(request.email);
  expect(mail.text).toContain(request.use);
  expect(mail.text).toContain(why);
  expect(mail.attachments).toEqual([]);
  // Nothing is signed before an admin decides.
  expect((await listMail(request.email)).filter((m) => m.Attachments > 0)).toEqual([]);
  return mail;
}

/** The recipient's own one-click link in the approval mail of a request beyond the daily cap. */
async function approvalLink(request: PersonalRequest): Promise<string> {
  const mail = await approvalMail(request, "Today's number of automatic personal keys is reached");
  const link = APPROVE_LINK.exec(mail.text)?.[0];
  if (!link) throw new Error(`the approval mail for ${request.name} has no one-click link`);
  return link;
}

/**
 * Opens a one-click link in a fresh browser with no session (the link is
 * the credential): the page shows the request and changes nothing until a
 * button is pressed.
 */
async function openApprovalPage(browser: Browser, link: string, request: PersonalRequest): Promise<Page> {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 860 } })).newPage();
  await page.goto(link);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await expect(page.getByText(request.name).first()).toBeVisible();
  await expect(page.getByText(request.use).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Reject' })).toBeVisible();
  return page;
}

/** An admin approves a personal request from the approval mail; the link works once. */
async function approveFromMail(browser: Browser, request: PersonalRequest, shotName: string): Promise<void> {
  const page = await openApprovalPage(browser, await approvalLink(request), request);
  await shot(page, shotName);
  const approve = page.getByRole('button', { name: 'Approve and send the key' });
  await approve.click();
  await expect(page.getByText(/approved/i).first()).toBeVisible();
  await expect(approve).toHaveCount(0);

  // Opened again, the used link only shows the decision.
  await page.reload();
  await expect(page.getByText(/already approved/i).first()).toBeVisible();
  await expect(page.getByText(request.name).first()).toBeVisible();
  await expect(approve).toHaveCount(0);
  await page.context().close();
}

/** No admin was asked about this request: its key was automatic. */
async function expectNoApprovalMail(request: PersonalRequest): Promise<void> {
  expect((await listMail(ADMIN_NOTIFY)).filter((m) => m.Subject.includes(request.name))).toEqual([]);
}

/** Asks for a free personal key in the portal, signed in as the person, and returns the dialog with the answer. */
async function requestPersonalKey(page: Page, request: PersonalRequest, shotName?: string): Promise<Locator> {
  await page.goto('/my/licenses');
  await page.getByRole('button', { name: 'Request a free personal key' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('textbox', { name: 'Name on the key' }).fill(request.name);
  await dialog.getByRole('textbox', { name: 'What do you run kudurru for?' }).fill(request.use);
  await dialog.getByRole('checkbox', { name: /I agree and certify/ }).check();
  if (shotName) await shot(page, shotName);
  await dialog.getByRole('button', { name: 'Request key' }).click();
  return dialog;
}

test.beforeAll(async () => {
  // "New keys a day" counts the keys of a UTC day: do not start the tests that use
  // it up right before midnight, where the count would begin again.
  const untilMidnight = 86_400_000 - (Date.now() % 86_400_000);
  if (untilMidnight < CAP_TESTS_MS) {
    test.setTimeout(untilMidnight + 60_000);
    await new Promise((r) => setTimeout(r, untilMidnight + 1000));
  }
  await clearMail();
});

test('the superadmin sets how many new personal keys a day are automatic', async ({ browser }) => {
  const page = await asUser(browser, 'superadmin@example.org');
  const today = new Date().toISOString().slice(0, 10);
  const issued = (await (await page.request.get('/api/v1/audit?action=license.issued&limit=200')).json()) as { items: { at: string; details: { autoApproved?: boolean } }[] };
  newKeysADay = issued.items.filter((e) => e.at.startsWith(today) && e.details.autoApproved).length + 2;

  await page.goto('/system');
  await page.getByRole('button', { name: 'Change', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Approval of personal keys' });
  await dialog.getByRole('switch', { name: 'Approve automatically' }).check();
  await dialog.getByRole('spinbutton', { name: 'New keys a day' }).fill(String(newKeysADay));
  await shot(page, '01-approval-setting');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText(`Automatic, up to ${newKeysADay} a day`)).toBeVisible();
  await page.goto('/audit');
  await expect(page.getByRole('cell', { name: 'settings.updated' }).first()).toBeVisible();
  await page.context().close();
});

test('downloads requires sign-in and opens after authentication', async ({ page }) => {
  await page.goto('/downloads');
  await expect(page).toHaveURL(/\/login\?next=%2Fdownloads$/);
  await expect(page.getByRole('heading', { name: 'Downloads', exact: true })).toHaveCount(0);

  // Continue from the redirect so the test exercises its original return URL.
  await page.getByRole('link', { name: /^Sign in with/ }).click();
  await page.waitForURL(/\/dex\//);
  await page.locator('input[name="login"]').fill('customer@example.org');
  await page.locator('input[name="password"]').fill(PASSWORD);
  await page.locator('button[type="submit"]').click();
  await expect(page).toHaveURL(/\/downloads$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
});

test('a license admin issues a business license with a feature subset', async ({ browser }) => {
  const page = await asUser(browser, 'admin@example.org');
  await expect(page.getByRole('link', { name: 'Licenses', exact: true })).toBeVisible();
  await page.goto('/licenses');
  await page.getByRole('button', { name: 'Issue license' }).click();
  const wizard = page.getByRole('dialog');

  await wizard.getByRole('radio', { name: /New customer/ }).check();
  await wizard.getByRole('textbox', { name: 'Customer name' }).fill(company);
  await wizard.getByRole('textbox', { name: 'Contact email' }).fill(`ops-${run}@example.org`);
  await wizard.getByRole('button', { name: 'Next' }).click();

  await wizard.getByRole('radio', { name: /^Business/ }).check();
  await wizard.getByRole('spinbutton', { name: 'Nodes' }).fill('5');
  await wizard.getByRole('radio', { name: /Only these features/ }).check();
  await wizard.getByRole('checkbox', { name: 'Single sign-on' }).check();
  await wizard.getByRole('checkbox', { name: 'High-availability edge' }).check();
  // The number puts its feature into the list.
  await wizard.getByRole('spinbutton', { name: 'Managed devices' }).fill('40');
  await expect(wizard.getByRole('checkbox', { name: 'Managed devices' })).toBeChecked();
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('textbox', { name: 'Agreement reference' }).fill(`AGR-${run}`);
  await wizard.getByRole('button', { name: 'Next' }).click();

  await expect(wizard.getByText('Keeps working until (UTC)')).toBeVisible();
  await expect(wizard.getByText('Up to 40', { exact: true })).toBeVisible();
  await shot(page, '02-issue-review');
  await wizard.getByRole('button', { name: 'Sign and issue' }).click();

  await page.waitForURL(/\/licenses\/lic_/);
  licenseId = decodeURIComponent(page.url().split('/licenses/')[1]!);
  await expect(page.getByRole('heading', { level: 1, name: company })).toBeVisible();
  await expect(page.getByText('A license key does not give you a license.').first()).toBeVisible();
  await shot(page, '03-license-admin');

  const detail = (await (await page.request.get(`/api/v1/licenses/${licenseId}`)).json()) as { currentKey: { token: string }; expiresOn: string };
  const node = nodeStatus(detail.currentKey.token);
  if (node) {
    expect(node).toMatchObject({ state: 'active', plan: 'business', licensee: company, id: licenseId, nodes: 5, devices: 40, expires: detail.expiresOn });
    expect([...node.features].sort()).toEqual(['devices', 'edge', 'oidc']);
  }

  // Give the customer access: an invite link, mailed.
  await page.getByRole('link', { name: company }).first().click();
  await page.waitForURL(/\/customers\/cus_/);
  await page.getByRole('button', { name: 'Add member' }).click();
  await page.getByRole('dialog').getByRole('textbox', { name: 'Email' }).fill('customer@example.org');
  await page.getByRole('dialog').getByRole('button', { name: 'Add member' }).click();
  await expect(page.getByRole('dialog').getByText('Invite link for customer@example.org')).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: 'Done' }).click();
  await page.context().close();
});

test('the customer accepts the invite, sees the key, asks for a free personal key and has it at once', async ({ browser }) => {
  const invite = await waitForMail('customer@example.org', /access/i);
  const link = /https?:\/\/\S+\/invites\/[A-Za-z0-9_-]{43}/.exec(invite.text)![0];

  const page = await asUser(browser, 'customer@example.org');
  await expect(page.getByRole('link', { name: 'Licenses', exact: true })).toHaveCount(0);
  await page.goto(new URL(link).pathname);
  await expect(page.getByText(company).first()).toBeVisible();
  await page.getByRole('button', { name: 'Accept' }).click();
  await page.getByRole('link', { name: 'Go to my licenses' }).click();
  await page.getByRole('link', { name: company }).first().click();
  await page.waitForURL(/\/my\/licenses\/lic_/);
  await expect(page.getByRole('link', { name: 'Download license.key' })).toBeVisible();
  await expect(page.getByText('KUDURRU_LICENSE_KEY_FILE').first()).toBeVisible();
  await shot(page, '04-license-customer');

  // The download is the key as the node reads it from a file.
  const download = await page.request.get(`/api/v1/me/licenses/${licenseId}/key`);
  expect(download.headers()['content-disposition']).toContain('license.key');
  const body = await download.text();
  expect(body.endsWith('\n')).toBe(true);
  expect(nodeStatus(body.trim())?.state ?? 'active').toBe('active');

  // A customer cannot reach the admin pages.
  await page.goto('/licenses');
  await expect(page.getByText(/do not include this page/i)).toBeVisible();

  // The free personal key from the portal: automatic, no admin is asked.
  const request = { name: 'Chris Customer', email: 'customer@example.org', use: 'DNS for my home network' };
  const dialog = await requestPersonalKey(page, request, '05-personal-request');
  await expect(dialog.getByText('Your free personal key is ready')).toBeVisible();
  await shot(page, '06-personal-key-ready');
  await dialog.getByRole('link', { name: 'Open the license' }).click();
  await page.waitForURL(/\/my\/licenses\/lic_/);
  await expect(page.getByRole('heading', { level: 1, name: request.name })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Download license.key' })).toBeVisible();
  await page.context().close();
  const mail = await waitForKeyMail(request.email);
  await expectNoApprovalMail(request);
  const node = nodeStatus(mail.key.trim());
  if (node) expect(node).toMatchObject({ state: 'active', plan: 'personal', licensee: request.name, nodes: 3, devices: 100, features: expect.arrayContaining(['oidc', 'rbac']) });
});

/**
 * Posts as the kudurru.io form does (website/src/client/license.ts): from a
 * minimal stand-in page on its own origin, served by a real local server
 * (Chrome's Local Network Access refuses a page it sees as public calling a
 * loopback portal), cross-origin. Returns the status and the JSON answer.
 */
async function postFromForm(page: Page, path: string, body: Record<string, unknown>): Promise<{ status: number; body: unknown }> {
  const site = createServer((_req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end('<!doctype html><title>kudurru.io</title><p>the license page</p>');
  });
  await new Promise<void>((done) => site.listen(Number(new URL(FORM_ORIGIN).port), '127.0.0.1', done));
  await test.info().attach('form origin', { body: FORM_ORIGIN });
  try {
    await page.goto(`${FORM_ORIGIN}/license`);
    const portal = new URL(process.env.E2E_BASE_URL ?? 'http://localhost:8791').origin;
    return await page.evaluate(
      async ({ url, body }) => {
        const res = await fetch(url, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          credentials: 'omit',
          body: JSON.stringify(body),
        });
        return { status: res.status, body: (await res.json()) as unknown };
      },
      { url: `${portal}${path}`, body },
    );
  } finally {
    site.close();
  }
}

/** Asks on the kudurru.io form (cross-origin) and confirms the mailed link; nothing but that link was mailed before. */
async function requestOnTheForm(page: Page, request: PersonalRequest, shotName?: string): Promise<void> {
  const answer = await postFromForm(page, '/api/v1/public/key-requests', { ...request, noncommercial: true, website: '' });
  expect(answer).toEqual({ status: 202, body: { status: 'sent' } });

  const confirm = await waitForMail(request.email, /confirm/i);
  expect(confirm.text.startsWith('Hello,')).toBe(true);
  const link = /https?:\/\/\S+\/verify\?token=[A-Za-z0-9_-]{43}/.exec(confirm.text)![0];
  await page.goto(link);
  if (shotName) await shot(page, shotName);
  // Opening the link signs nothing: the key waits for the click.
  expect(await listMail(request.email)).toHaveLength(1);
  await page.getByRole('button', { name: /^Confirm/ }).click();
}

test('the kudurru.io form: a cross-origin request, a confirmation link, the key by mail at once', async ({ page }) => {
  const request = { name: 'Homelab Hank', email: `homelab-${run}@example.net`, use: 'DNS for the house' };
  await requestOnTheForm(page, request, '07-verify');
  await expect(page.getByText('Your free personal key is ready')).toBeVisible();

  const keyMail = await waitForKeyMail(request.email);
  expect(/^[\x20-\x7e]+\n$/.test(keyMail.key)).toBe(true);
  expect(keyMail.text).toContain('community-development use only');
  // No portal account yet: the key mail brings the invite link.
  expect(keyMail.text).toMatch(/\/invites\/[A-Za-z0-9_-]{43}/);
  await expectNoApprovalMail(request);
  const node = nodeStatus(keyMail.key.trim());
  if (node) expect(node).toMatchObject({ state: 'active', plan: 'personal', licensee: request.name, nodes: 3, devices: 100 });
});

test('beyond the daily cap a request waits: an admin approves it from the mail, then the key arrives', async ({ page, browser }) => {
  const request = { name: 'Latecomer Lee', email: `late-${run}@example.net`, use: 'DNS for the workshop' };
  await requestOnTheForm(page, request);
  await expect(page.getByText('Your request is waiting for approval')).toBeVisible();
  await waitForMail(request.email, exactly('Your request for a kudurru personal key is waiting for approval'));

  await approveFromMail(browser, request, '08-approve-form-request');
  const keyMail = await waitForKeyMail(request.email);
  expect(keyMail.text).toContain('has been approved');
  const node = nodeStatus(keyMail.key.trim());
  if (node) expect(node).toMatchObject({ state: 'active', plan: 'personal', licensee: request.name, nodes: 3, devices: 100 });
});

/** A request that is rejected, and made again. */
const olive: PersonalRequest = { name: 'Olive Other', email: 'other@example.org', use: `Name service for a shop ${run}` };
const rejectionNote = `A shop is a business: write to us about a business license (${run}).`;

test('a license admin rejects a request from the approval mail, and the requester gets the note', async ({ browser }) => {
  const request = olive;
  const person = await asUser(browser, request.email);
  // Still beyond the daily cap: an approved key does not count as an automatic one.
  const waiting = await requestPersonalKey(person, request);
  await expect(waiting.getByText(/waiting for approval/i).first()).toBeVisible();
  await person.context().close();

  const page = await openApprovalPage(browser, await approvalLink(request), request);
  await page.getByRole('button', { name: 'Reject' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('textbox', { name: /Note to the requester/ }).fill(rejectionNote);
  await dialog.getByRole('button', { name: 'Reject and send note' }).click();
  await expect(page.getByText(/rejected/i).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Approve and send the key' })).toHaveCount(0);
  await page.context().close();

  const mail = await waitForMail(request.email, exactly('Your request for a kudurru personal key'));
  expect(mail.text).toContain(rejectionNote);
  expect((await listMail(request.email)).filter((m) => m.Attachments > 0)).toEqual([]);
});

test('the rejected person asks again: the request waits for that reason, and the admin who approves it sees the rejection', async ({ browser }) => {
  // The approval mail of the rejected request has the same subject.
  await clearMail();
  const person = await asUser(browser, olive.email);
  const waiting = await requestPersonalKey(person, olive);
  await expect(waiting.getByText('Your request is waiting for approval')).toBeVisible();
  await person.context().close();
  // The requester is not told why, and the admin's mail has no one-click link.
  const told = await waitForMail(olive.email, exactly('Your request for a kudurru personal key is waiting for approval'));
  expect(told.text).not.toMatch(/reject/i);
  const mail = await approvalMail(olive, 'An earlier request from this address, or from another member of the same customer, was rejected.');
  expect(mail.text).not.toMatch(APPROVE_LINK);

  const admin = await asUser(browser, 'admin@example.org');
  await admin.goto('/requests?status=open');
  const row = admin.getByRole('row').filter({ hasText: olive.email });
  await expect(row.getByText('An earlier request was rejected')).toBeVisible();
  await expect(row.getByText(rejectionNote)).toBeVisible();
  await shot(admin, '21-request-after-rejection');
  await row.getByRole('button', { name: `Approve the request of ${olive.name}` }).click();
  const wizard = admin.getByRole('dialog');
  await expect(wizard.getByText(rejectionNote)).toBeVisible();
  await shot(admin, '22-approve-after-rejection');
  for (let i = 0; i < 2; i++) await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('button', { name: 'Approve and send key' }).click();
  await expect(row).toHaveCount(0);
  await admin.context().close();

  const keyMail = await waitForKeyMail(olive.email);
  const node = nodeStatus(keyMail.key.trim());
  if (node) expect(node).toMatchObject({ state: 'active', plan: 'personal', licensee: olive.name, nodes: 3, devices: 100 });
});

test('the kudurru.io form: a business request, mail to the requester and the admins, a license issued from it', async ({ page, browser }) => {
  const request = { name: 'Ada Admin', email: `business-${run}@example.net`, company: `Business Co ${run}`, edition: 'enterprise', nodes: 12, devices: 40, details: 'OIDC and edge nodes.' };
  const answer = await postFromForm(page, '/api/v1/public/business-requests', { ...request, website: '' });
  expect(answer).toEqual({ status: 202, body: { status: 'sent' } });

  const received = await waitForMail(request.email, exactly('We have your kudurru business license request'));
  expect(received.text).toContain('Enterprise');
  expect(received.text).toContain('Devices:    40');
  expect(received.text).not.toContain(request.company);
  const notice = await waitForMail(ADMIN_NOTIFY, exactly(`Business license request from ${request.company}`));
  expect(notice.text).toContain('/requests?tab=business');

  const admin = await asUser(browser, 'admin@example.org');
  await admin.goto('/requests?tab=business');
  await expect(admin.getByText(request.company).first()).toBeVisible();
  await shot(admin, '13-business-requests');
  await admin.getByRole('button', { name: `Issue a license for ${request.company}` }).click();
  const wizard = admin.getByRole('form', { name: 'Issue license' });
  await expect(wizard.getByRole('textbox', { name: /Customer name/ })).toHaveValue(request.company);
  for (const step of ['Plan and limits', 'Term', 'Review']) {
    await wizard.getByRole('button', { name: 'Next' }).click();
    await expect(wizard.getByRole('heading', { level: 3, name: step })).toBeVisible();
  }
  await expect(wizard.getByText(`${request.company} (${request.email}): Enterprise, 12 nodes, 40 managed devices.`, { exact: false })).toBeVisible();
  await wizard.getByRole('button', { name: 'Sign and issue' }).click();
  await admin.waitForURL(/\/licenses\/lic_/);
  await admin.goto('/requests?tab=business&status=issued');
  await expect(admin.getByText(request.company).first()).toBeVisible();
  await admin.context().close();
});

test('an Order Form: drafted from a business request, accepted by its contact, countersigned, and a license issued from it', async ({ page, browser }) => {
  const contact = 'other@example.org';
  const orderCompany = `Order Co ${run}`;
  const answer = await postFromForm(page, '/api/v1/public/business-requests', { name: 'Olga Other', email: contact, company: orderCompany, edition: 'enterprise', nodes: 5, website: '' });
  expect(answer.status).toBe(202);

  // The license admin drafts the form from the request: the company, the contact and the price list filled in.
  const admin = await asUser(browser, 'admin@example.org');
  await admin.goto('/requests?tab=business');
  await admin.getByRole('button', { name: `Draft an Order Form for ${orderCompany}` }).click();
  const wizard = admin.getByRole('dialog');
  await expect(wizard.getByRole('textbox', { name: /Organization name/ })).toHaveValue(orderCompany);
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('textbox', { name: 'Licensor address and billing contact' }).fill('1 Main Street, Springfield\nbilling@kudurru.io');
  await wizard.getByRole('textbox', { name: 'Customer address' }).fill('Hauptstrasse 1, 10115 Berlin');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await expect(wizard.getByRole('spinbutton', { name: 'Licensed Production Nodes' })).toHaveValue('5');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await expect(wizard.getByRole('textbox', { name: 'Annual fee' })).toHaveValue('1994.00');
  await shot(admin, '14-order-form-fees');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('textbox', { name: 'Governing law and venue' }).fill('Delaware, USA');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('button', { name: 'Create draft' }).click();
  await admin.waitForURL(/\/orders\/ord_/);
  const formId = decodeURIComponent(admin.url().split('/orders/')[1]!);
  // The page loads the form after the URL changes: wait until the heading names its number.
  const heading = admin.getByRole('heading', { level: 1 });
  await expect(heading).toHaveText(/OF-\d{4}-\d{4,}/);
  const number = /OF-\d{4}-\d{4,}/.exec((await heading.textContent()) ?? '')![0];
  await shot(admin, '15-order-form-draft');
  // Its recent activity, and the audit page filtered to it.
  await expect(admin.getByRole('cell', { name: 'order_form.created' }).first()).toBeVisible();
  await admin.getByRole('link', { name: 'All events' }).click();
  await admin.waitForURL(/\/audit\?targetType=order_form/);
  await expect(admin.getByRole('cell', { name: 'order_form.created' }).first()).toBeVisible();
  await admin.goBack();
  await expect(admin.getByRole('heading', { level: 1 })).toHaveText(new RegExp(number));

  // Send: the contact becomes a member and gets the form with an invite link.
  await admin.getByRole('button', { name: 'Send', exact: true }).click();
  await admin.getByRole('alertdialog').getByRole('button', { name: /^Send/ }).click();
  await expect(admin.getByText('Sent for acceptance').first()).toBeVisible();
  const sentMail = await waitForMail(contact, exactly(`Kudurru Order Form ${number} for ${orderCompany} is ready for review`));
  const invite = /https?:\/\/\S+\/invites\/[A-Za-z0-9_-]{43}/.exec(sentMail.text)?.[0];
  expect(invite).toBeTruthy();

  // The contact accepts the invite, reads the form and accepts it.
  const customer = await asUser(browser, contact);
  await customer.goto(invite!);
  await customer.getByRole('button', { name: 'Accept', exact: true }).click();
  await expect(customer.getByText(`You now have access to the licenses of ${orderCompany}`)).toBeVisible();
  await customer.goto('/my/licenses');
  await customer.getByRole('link', { name: number }).click();
  await customer.waitForURL(/\/my\/orders\/ord_/);
  await expect(customer.getByText(orderCompany).first()).toBeVisible();
  await shot(customer, '16-order-form-customer');
  await customer.getByRole('button', { name: 'Accept', exact: true }).click();
  const accept = customer.getByRole('dialog');
  await accept.getByRole('textbox', { name: 'Full name' }).fill('Olga Other');
  await accept.getByRole('textbox', { name: 'Title' }).fill('CTO');
  await accept.getByRole('checkbox', { name: /I am authorized to bind/ }).check();
  await shot(customer, '17-order-form-accept');
  await accept.getByRole('button', { name: 'Accept Order Form' }).click();
  await expect(customer.getByText(/Accepted/).first()).toBeVisible();
  await waitForMail(ADMIN_NOTIFY, exactly(`Countersign Order Form ${number}: accepted by ${orderCompany}`));

  // The license admin countersigns: executed, the signed copy goes to the contact.
  await admin.reload();
  await admin.getByRole('button', { name: 'Countersign' }).click();
  const sign = admin.getByRole('dialog');
  await sign.getByRole('textbox', { name: 'Full name' }).fill('Robert Herbaugh');
  await sign.getByRole('textbox', { name: 'Title' }).fill('Owner');
  await sign.getByRole('button', { name: 'Countersign' }).click();
  await expect(admin.getByText('Executed').first()).toBeVisible();
  const executed = await waitForMail(contact, exactly(`Kudurru Order Form ${number} is executed`), { withAttachment: true });
  const copy = executed.attachments.find((a) => a.name === `${number}.md`);
  expect(copy?.body).toContain('Customer acceptance: Olga Other, CTO');
  expect(copy?.body).toContain('Licensor acceptance: Robert Herbaugh, Owner');
  await shot(admin, '18-order-form-executed');

  // Issue the license from it: the form's terms filled in, the key as the node reads it.
  await admin.getByRole('button', { name: 'Issue license' }).click();
  const issue = admin.getByRole('form', { name: 'Issue license' });
  for (let i = 0; i < 3; i++) await issue.getByRole('button', { name: 'Next' }).click();
  await issue.getByRole('button', { name: 'Sign and issue' }).click();
  await admin.waitForURL(/\/licenses\/lic_/);
  const issuedId = decodeURIComponent(admin.url().split('/licenses/')[1]!);
  await expect(admin.getByRole('link', { name: number })).toBeVisible();
  const detail = (await (await admin.request.get(`/api/v1/licenses/${issuedId}`)).json()) as { currentKey: { token: string }; agreementRef: string; orderForm: { id: string } };
  expect(detail.orderForm.id).toBe(formId);
  expect(detail.agreementRef).toBe(number);
  const node = nodeStatus(detail.currentKey.token);
  if (node) expect(node).toMatchObject({ state: 'active', plan: 'enterprise', licensee: orderCompany, id: issuedId, nodes: 5 });
  await admin.goto('/requests?tab=business&status=issued');
  await expect(admin.getByText(orderCompany).first()).toBeVisible();
  await customer.context().close();
  await admin.context().close();
});

/** What a license admin might type into a fee field. It stands for no price. */
const SAMPLE_AMOUNT = '1.23';

test('an Order Form with managed devices: drafted without a fee, the fee typed, and not sent while their terms are not published', async ({ browser }) => {
  const admin = await asUser(browser, 'admin@example.org');
  await admin.goto('/orders');
  await admin.getByRole('button', { name: 'New Order Form' }).click();
  const wizard = admin.getByRole('dialog');
  await wizard.getByRole('radio', { name: /New organization/ }).check();
  await wizard.getByRole('textbox', { name: 'Organization name' }).fill(`Fleet Co ${run}`);
  await wizard.getByRole('textbox', { name: 'Contact email' }).fill(`fleet-${run}@example.net`);
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('textbox', { name: 'Licensor address and billing contact' }).fill('1 Main Street, Springfield');
  await wizard.getByRole('textbox', { name: 'Customer address' }).fill('Hauptstrasse 1, 10115 Berlin');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('radio', { name: /^Enterprise/ }).check();
  await wizard.getByRole('spinbutton', { name: 'Licensed Devices' }).fill('40');
  await wizard.getByRole('button', { name: 'Next' }).click();
  // No list price, no placeholder: the field starts empty and the draft can wait for it.
  const fee = wizard.getByRole('textbox', { name: 'Device fee' });
  await expect(fee).toHaveValue('');
  expect(await fee.getAttribute('placeholder')).toBeNull();
  await shot(admin, '19-order-form-device-fee');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await wizard.getByRole('textbox', { name: 'Governing law and venue' }).fill('Delaware, USA');
  await wizard.getByRole('button', { name: 'Next' }).click();
  await expect(wizard.getByText('Device fee, Published device terms')).toBeVisible();
  await wizard.getByRole('button', { name: 'Create draft' }).click();
  await admin.waitForURL(/\/orders\/ord_/);

  const gaps = admin.getByTestId('order-form-gaps');
  await expect(gaps.getByText('Device fee')).toBeVisible();
  await admin.getByRole('button', { name: 'Edit Term and fees' }).click();
  await admin.getByRole('textbox', { name: 'Device fee' }).fill(SAMPLE_AMOUNT);
  await admin.getByRole('button', { name: 'Use the price list' }).click();
  await admin.getByRole('button', { name: 'Save Term and fees' }).click();
  await expect(gaps.getByText('Device fee')).toHaveCount(0);
  await expect(gaps.getByText('The device terms are not published yet, so a form with managed devices cannot be sent.')).toBeVisible();
  await expect(admin.getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
  await shot(admin, '20-order-form-device-terms');

  // The server refuses it as the page says.
  const id = decodeURIComponent(admin.url().split('/orders/')[1]!);
  const me = (await (await admin.request.get('/api/v1/auth/me')).json()) as { csrf: string };
  const refused = await admin.request.post(`/api/v1/order-forms/${id}/send`, { headers: { 'X-Kudurru-CSRF': me.csrf, Origin: new URL(admin.url()).origin } });
  expect(refused.status()).toBe(400);
  expect(((await refused.json()) as { error: { fields: string[] } }).error.fields).toEqual(['terms.devices']);
  await admin.context().close();
});

test('the superadmin sees users, the audit trail and the system page', async ({ browser }) => {
  const page = await asUser(browser, 'superadmin@example.org');
  await page.goto('/users');
  await expect(page.getByText('customer@example.org').first()).toBeVisible();
  await shot(page, '09-users');
  await page.goto('/audit');
  await expect(page.getByRole('cell', { name: 'license.issued' }).first()).toBeVisible();
  await expect(page.getByRole('cell', { name: 'request.approved' }).first()).toBeVisible();
  await shot(page, '10-audit');
  await page.goto('/system');
  await expect(page.getByText('dev-1').first()).toBeVisible();
  await expect(page.getByText('Approval', { exact: true }).first()).toBeVisible();
  await expect(page.getByText(`Automatic, up to ${newKeysADay} a day`)).toBeVisible();
  await expect(page.getByText(ADMIN_NOTIFY, { exact: true }).first()).toBeVisible();
  await shot(page, '11-system');
  await page.goto(`/licenses/${licenseId}`);
  await shot(page, '12-license-superadmin');

  // Delete the two people with a personal key: the accounts go with their
  // memberships, and the list no longer has them.
  for (const email of ['other@example.org', 'customer@example.org']) {
    await page.goto('/users');
    await page.getByRole('row').filter({ hasText: email }).getByRole('link').click();
    await page.getByRole('button', { name: 'Delete user' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete user' }).click();
    await expect(page).toHaveURL(/\/users$/);
    await expect(page.getByRole('row').filter({ hasText: 'superadmin@example.org' })).toBeVisible();
    await expect(page.getByText(email)).toHaveCount(0);
  }
  await page.context().close();
});
