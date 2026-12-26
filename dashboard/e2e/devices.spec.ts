// Managed devices against the real server (dev-docs/device-agent.md 2.1): the
// journey of somebody at home, from a node without a key to a laptop that is
// protected, then what an administrator does with devices. The laptop is played
// by this file with the requests of the agent API (5.9) and DNS over HTTPS.
//
// The tests share one node and run in order; each starts where the last one
// ended. The node starts without a key, and the first test pastes one that
// covers five devices.
import { request as pwRequest, type APIRequestContext, type Page } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import { env, expect, expectRendered, main, settle, test } from './fixtures';
import { ADMIN_USER, E2E_DEVICES_LICENSE_KEY, startServer, type Server } from './support/kudurru';
import { decodeAnswer, encodeQuery, TYPE_A, UPSTREAM_A } from './support/dns';

/** An address of this machine that is not loopback, as a laptop in the network would use. */
function lanAddress(): string | undefined {
  return Object.values(os.networkInterfaces()).flat().find((a) => a?.family === 'IPv4' && !a.internal)?.address;
}

/** The parts of an enrollment link that this file reads (5.3). */
interface Bundle {
  i: string;
  t: string;
  p: string[];
  e: { n: string; d: string; u: string; s: string }[];
}

function openLink(text: string): Bundle {
  const m = /kudurru-agent:\/\/enroll#kdl1_([A-Za-z0-9_-]+)/.exec(text);
  if (!m?.[1]) throw new Error(`no enrollment link in ${text.slice(0, 80)}`);
  return JSON.parse(Buffer.from(m[1], 'base64url').toString()) as Bundle;
}

/** A laptop: its credential, and the requests the agent sends with it. */
class Laptop {
  readonly id = Array.from(randomBytes(12), (b) => 'abcdefghijklmnopqrstuvwxyz234567'[b & 31]).join('');
  private readonly credential = `kdd_${this.id}_${randomBytes(32).toString('base64url')}`;

  constructor(private readonly api: APIRequestContext, private readonly hostname: string) {}

  enroll(link: Bundle) {
    return this.api.post('/kudurru-agent/v1/enroll', {
      headers: { Authorization: `Bearer ${link.t}`, 'Kudurru-Agent-Format': '1' },
      data: {
        credential: { id: this.id, sha256: createHash('sha256').update(this.credential).digest('hex') },
        activation: 'token',
        device: { hostname: this.hostname, platform: 'windows', osVersion: '10.0.26200', arch: 'amd64', agentVersion: '0.3.0', machine: createHash('sha256').update(`kudurru-device:${link.i}:${this.hostname}`).digest('hex') },
      },
    });
  }

  /** What the agent says once DNS goes through the server. */
  report() {
    const now = new Date().toISOString().replace(/\.\d+Z$/, 'Z');
    return this.api.post('/kudurru-agent/v1/status', {
      headers: { Authorization: `Bearer ${this.credential}`, 'Kudurru-Agent-Format': '1' },
      data: { agentVersion: '0.3.0', osVersion: '10.0.26200', protection: 'protected', reason: '', since: now, strict: 'off', endpoint: 'home', endpoints: [{ id: 'home', ok: true, reason: '', checkedAt: now }], gaps: [], tamper: [] },
    });
  }

  /**
   * One DNS question, as the agent sends it: with an OPT record, so that a refusal can name its reason.
   * A refusal is DNS too (5.8): the HTTP status stays 200, the RCODE is REFUSED and the text says why.
   */
  async resolve(name: string): Promise<string> {
    const question = encodeQuery(0, name, TYPE_A);
    question.writeUInt16BE(1, 10); // ARCOUNT
    const opt = Buffer.from([0, 0, 41, 0x04, 0xd0, 0, 0, 0, 0, 0, 0]);
    const reply = await this.api.post('/dns-query', {
      headers: { Authorization: `Bearer ${this.credential}`, 'Content-Type': 'application/dns-message', Accept: 'application/dns-message' },
      data: Buffer.concat([question, opt]),
    });
    if (reply.status() !== 200) return `HTTP ${reply.status()}`;
    const body = await reply.body();
    const { rcode, a } = decodeAnswer(body);
    if (rcode === 0) return a.join(' ');
    return `RCODE ${rcode} ${/kudurru:[a-z-]+/.exec(body.toString('latin1'))?.[0] ?? ''}`.trim();
  }
}

const REFUSED = 5;

test.describe.configure({ mode: 'serial' });

let server: Server;
let agentAPI: APIRequestContext;
let laptop: Laptop;
const password = `devices-${Date.now()}-password`;

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  server = await startServer(env('KUDURRU_E2E_BIN_PATH'), { upstream: env('KUDURRU_E2E_UPSTREAM'), node: 'e2e-devices', adminPassword: password, community: true });
  agentAPI = await pwRequest.newContext({ baseURL: `https://${server.devices}`, ignoreHTTPSErrors: true });
  laptop = new Laptop(agentAPI, 'Danas Laptop');
});
test.afterAll(async () => {
  await agentAPI?.dispose();
  await server?.stop();
});

/** Opens a page signed in; the login goes past the form, which other specs cover. */
async function open(page: Page, route: string): Promise<void> {
  const login = await page.request.post(`${server.url}/api/v1/auth/login`, { data: { username: ADMIN_USER, password } });
  expect(login.ok(), 'login').toBe(true);
  await page.goto(`${server.url}${route}`);
  await settle(page);
}

const dialog = (page: Page, name: string) => page.getByRole('dialog', { name });

test('without a key the page asks for one, and a pasted key opens it at once', async ({ page }) => {
  await open(page, '/devices');
  const locked = page.getByTestId('locked-devices');
  await expect(locked).toContainText('Adding devices needs a license key');
  await locked.getByRole('link', { name: 'Enter a license key' }).click();

  const field = main(page).getByRole('textbox', { name: 'License key' });
  await expect(field).toBeFocused();
  await field.fill(fs.readFileSync(E2E_DEVICES_LICENSE_KEY, 'utf8'));
  await main(page).getByRole('button', { name: 'Save key' }).click();
  await expect(main(page).getByText('The license key is saved')).toBeVisible();
  await expect(page.getByTestId('license-devices')).toHaveText('0 of 5');
  await expect(page.getByTestId('feature-devices')).toContainText('Included');

  await page.getByRole('navigation', { name: 'Side navigation' }).getByRole('link', { name: 'Devices', exact: true }).click();
  await expect(main(page).getByRole('button', { name: 'Add your first device' })).toBeVisible();
  await expect(page.getByTestId('device-seats')).toHaveText('0 of 5 devices');
});

test('adding the first laptop takes one dialog, and the laptop appears in it', async ({ page }) => {
  await open(page, '/devices');
  await main(page).getByRole('button', { name: 'Add your first device' }).click();
  const add = dialog(page, 'Add a device');
  const port = server.devices.split(':')[1];
  // The browser of this test is on the server itself, so the suggestion can be any address of it.
  await add.getByRole('textbox', { name: /^Address of this server in your network/ }).fill(`${lanAddress() ?? 'dns.home.example'}:${port}`);
  await expect(page.getByTestId('device-away-empty')).toBeVisible();
  await add.getByRole('button', { name: 'Create link' }).click();

  const arrival = page.getByTestId('device-arrival');
  await expect(arrival).toContainText('Waiting for the laptop');
  await add.getByRole('radio', { name: 'Windows' }).click();
  const link = openLink(await page.getByTestId('device-link').innerText());
  expect(link.p.length).toBeGreaterThan(0);
  expect(link.e).toEqual([{ n: 'home', d: `https://${lanAddress() ?? 'dns.home.example'}:${port}/dns-query`, u: 'pin', s: 'lan' }]);

  expect((await laptop.enroll(link)).status()).toBe(201);
  expect((await laptop.report()).status()).toBe(204);
  await expect(arrival).toContainText('Danas Laptop');
  await expect(arrival).toContainText('Protected');
  await expect(arrival).not.toContainText('Waiting');
  // The link is used up: another machine cannot come in with it.
  expect((await new Laptop(agentAPI, 'Somebody Else').enroll(link)).status()).toBe(401);
  await add.getByRole('button', { name: 'Done' }).click();
  await expect(main(page).getByRole('link', { name: 'Danas Laptop' })).toBeVisible();
  await expectRendered(page);
});

test('a link that ends while the dialog waits is replaced in the same dialog', async ({ page }) => {
  await open(page, '/devices');
  await main(page).getByRole('button', { name: 'Add a device', exact: true }).click();
  const add = dialog(page, 'Add a device');
  await add.getByRole('button', { name: 'Create link' }).click();
  const arrival = page.getByTestId('device-arrival');
  await expect(arrival).toContainText('Waiting for the laptop');
  await add.getByRole('radio', { name: 'Windows' }).click();
  const first = openLink(await page.getByTestId('device-link').innerText());

  const { csrf } = (await (await page.request.get(`${server.url}/api/v1/auth/me`)).json()) as { csrf: string };
  const { items } = (await (await page.request.get(`${server.url}/api/v1/devices/tokens`)).json()) as { items: { id: string; uses: number }[] };
  const unused = items.find((t) => t.uses === 0);
  expect((await page.request.delete(`${server.url}/api/v1/devices/tokens/${unused?.id}`, { headers: { 'X-Kudurru-CSRF': csrf } })).status()).toBe(204);
  await expect(arrival).toContainText('The link was deleted');
  expect((await new Laptop(agentAPI, 'Too Late').enroll(first)).status()).toBe(401);

  await arrival.getByRole('button', { name: 'Create a new link' }).click();
  await expect(arrival).toContainText('Waiting for the laptop');
  await add.getByRole('radio', { name: 'Windows' }).click();
  expect(openLink(await page.getByTestId('device-link').innerText()).t).not.toBe(first.t);
  await add.getByRole('button', { name: 'Done' }).click();
});

test('its queries carry its name in the query log and the client list', async ({ page }) => {
  expect(await laptop.resolve('www.example.com')).toBe(UPSTREAM_A);

  await open(page, '/queries?client=device%3Adanas-laptop');
  // The query log writes in batches.
  await expect(async () => {
    await page.reload();
    await settle(page);
    await expect(main(page).getByRole('row').filter({ hasText: 'danas-laptop' }).filter({ hasText: 'www.example.com' }).first()).toBeVisible({ timeout: 1000 });
  }).toPass({ timeout: 20_000 });
  await expectRendered(page);

  await page.goto(`${server.url}/clients`);
  await settle(page);
  const row = main(page).getByRole('row').filter({ hasText: 'danas-laptop' });
  await expect(row).toHaveCount(1);
  await row.getByRole('link', { name: 'managed device' }).click();
  await expect(main(page).getByRole('heading', { level: 1, name: 'Danas Laptop' })).toBeVisible();
  await expect(page.getByTestId('device-protection')).toContainText('Protected');
  await expectRendered(page);
});

test('a full license stops new devices and leaves the others alone', async ({ page }) => {
  await open(page, '/devices?tab=links');
  await main(page).getByRole('button', { name: 'New link' }).click();
  const add = dialog(page, 'Add a device');
  await add.getByRole('textbox', { name: /^Description/ }).fill('Class laptops');
  await add.getByRole('spinbutton', { name: /^Number of devices/ }).or(add.getByLabel(/^Number of devices/)).first().fill('10');
  await add.getByRole('button', { name: 'Create link' }).click();
  await add.getByRole('radio', { name: 'Windows' }).click();
  const link = openLink(await page.getByTestId('device-link').innerText());
  for (let i = 1; i <= 4; i++) expect((await new Laptop(agentAPI, `Class ${i}`).enroll(link)).status(), `laptop ${i}`).toBe(201);
  expect((await new Laptop(agentAPI, 'Class 5').enroll(link)).status(), 'the sixth device').toBe(402);
  await add.getByRole('button', { name: 'Done' }).click();

  await page.goto(`${server.url}/devices`);
  await settle(page);
  await expect(page.getByTestId('device-seats')).toHaveText('5 of 5 devices');
  await expect(page.getByTestId('device-lock')).toContainText('All 5 licensed devices are in use');
  await expect(main(page).getByRole('button', { name: 'Add a device', exact: true })).toHaveAttribute('aria-disabled', 'true');
  expect(await laptop.resolve('example.org'), 'a device from before the limit').toBe(UPSTREAM_A);
  await expectRendered(page);
});

test('disabling and revoking cut a device off at its next query', async ({ page }) => {
  await open(page, '/devices');
  await main(page).getByRole('link', { name: 'Danas Laptop' }).click();
  await main(page).getByRole('button', { name: 'Disable' }).click();
  await expect(main(page).getByRole('button', { name: 'Enable' })).toBeVisible();
  await expect.poll(() => laptop.resolve('example.org')).toBe(`RCODE ${REFUSED} kudurru:device-disabled`);
  await main(page).getByRole('button', { name: 'Enable' }).click();
  await expect.poll(() => laptop.resolve('example.org')).toBe(UPSTREAM_A);

  await main(page).getByRole('button', { name: 'Revoke' }).click();
  await dialog(page, 'Revoke Danas Laptop?').getByRole('button', { name: 'Revoke' }).click();
  await expect(main(page).getByRole('heading', { level: 1, name: 'Devices' })).toBeVisible();
  await expect(main(page).getByRole('link', { name: 'Danas Laptop' })).toHaveCount(0);
  await expect.poll(() => laptop.resolve('example.org')).toBe(`RCODE ${REFUSED} kudurru:device-unknown`);

  // The class came in with a link that has uses left: the dialog offers to end it too.
  await main(page).getByRole('checkbox', { name: 'Select Class 1' }).click();
  await main(page).getByRole('button', { name: 'Revoke' }).click();
  const revoke = dialog(page, 'Revoke Class 1?');
  await expect(revoke.getByRole('checkbox', { name: 'Delete the link “Class laptops” too' })).toBeChecked();
  await revoke.getByRole('button', { name: 'Revoke' }).click();
  await expect(main(page).getByRole('link', { name: 'Class 1' })).toHaveCount(0);
  await main(page).getByRole('tab', { name: 'Links' }).or(main(page).getByRole('button', { name: 'Links' })).or(main(page).getByRole('link', { name: 'Links' })).first().click();
  await expect(main(page).getByRole('table', { name: 'Links' })).not.toContainText('Class laptops');
  await expectRendered(page);
});
