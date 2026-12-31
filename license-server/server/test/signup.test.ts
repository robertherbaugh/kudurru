// "Create account" for invited people (auth/signup.ts) against a fake
// authentik: the redirect to the flow for invitations with the authorization
// request as `next` and the invitation that holds the address, the
// longer lifetime of such a sign-in, the whole way to the invite page, and
// every case that falls back: authentik refusing or down (the public flow,
// without the address), no working invite or no flow configured (an ordinary
// sign-in). Neither the API token nor the address reaches a log line.
import { afterAll, afterEach, beforeAll, beforeEach, expect, setSystemTime, test } from 'bun:test';
import type { AuthConfig } from '../../shared/api';
import { authHandlers } from '../api/auth';
import { customerHandlers } from '../api/customers';
import { INVITATION_NAME, SIGNUP_TTL_MS, setSignupClient, SignupClient, type AuthentikFetch } from '../auth/signup';
import type { Config } from '../config';
import { mergeHandlers } from '../http/router';
import { LOGIN_TTL_MS } from '../auth/oidc';
import { MemoryLogger } from '../log';
import { callJson, makeTestApp, type TestApp } from './call';
import { describeDb, useTestDb as fileDatabase } from './db';
import { FakeOp } from './fakeop';
import { createCustomer, createUser, signInAs, testConfig } from './fixtures';

const REDIRECT_URI = 'http://localhost:8790/api/v1/auth/callback';
const FLOW_PK = '6f0c3f0e-7b0a-4c52-9d0e-0d2f5a1b9c11';
const INVITATION_PK = 'a5d1c1de-3a55-4f43-8a4b-2f1f0e6f7a22';
const API_TOKEN = 'authentik-token-xyz';

test('no sign-up when the authorization endpoint is on another origin than the flow', async () => {
  const config = testConfig({ oidc: { issuer: 'https://auth.example.org/application/o/portal/' }, signup: { flow: 'enroll', invitationFlow: 'invited', apiToken: API_TOKEN } });
  const log = new MemoryLogger();
  let requests = 0;
  const client = new SignupClient(config, () => {
    requests++;
    return Promise.resolve(Response.json({ pk: INVITATION_PK }));
  });
  const at = (authorize: string) => client.enrollmentUrl(log, new URL(authorize), 'a@example.org', new Date(Date.now() + SIGNUP_TTL_MS));
  expect(await at('https://other.example/authorize?x=1')).toBeNull();
  expect(requests).toBe(0);
  expect(log.find('sign-up not started: the authorization endpoint is not on the origin of OIDC_ISSUER')).toHaveLength(1);
  expect((await at('https://auth.example.org/authorize?x=1'))?.pathname).toBe('/if/flow/invited/');
});

describeDb('sign-up of invited people', () => {
  const t = fileDatabase();
  let op: FakeOp;
  let base: string;
  const apps: TestApp[] = [];
  let requests: { method: string; url: string; auth: string | null; redirect: string | undefined; body: Record<string, unknown> | null }[] = [];
  /** What the fake authentik answers, by path suffix. */
  let answers: { flow: () => Response; invitation: () => Response };

  beforeAll(async () => {
    op = await FakeOp.start({ redirectUri: REDIRECT_URI, issuerPath: '/application/o/license-portal' });
    base = new URL(op.issuer).origin;
  });
  beforeEach(() => {
    requests = [];
    answers = { flow: () => Response.json({ pk: FLOW_PK }), invitation: () => Response.json({ pk: INVITATION_PK }, { status: 201 }) };
  });
  afterEach(() => setSystemTime());
  afterAll(async () => {
    for (const a of apps) await a.close();
    op.close();
  });

  const authentik: AuthentikFetch = (url, init) => {
    requests.push({
      method: init.method ?? 'GET',
      url,
      auth: new Headers(init.headers).get('authorization'),
      redirect: init.redirect,
      body: typeof init.body === 'string' ? (JSON.parse(init.body) as Record<string, unknown>) : null,
    });
    return Promise.resolve(url.includes('/flows/instances/') ? answers.flow() : answers.invitation());
  };

  function app(signup: Config['signup'] = { flow: 'enroll', invitationFlow: 'invited', apiToken: API_TOKEN }): TestApp {
    const config = testConfig({ oidc: { issuer: op.issuer, clientId: op.clientId, clientSecret: op.clientSecret }, signup });
    setSignupClient(config, new SignupClient(config, authentik));
    const a = makeTestApp({ handlers: mergeHandlers(authHandlers, customerHandlers), db: t.db, config, log: new MemoryLogger() });
    apps.push(a);
    return a;
  }

  let n = 0;
  async function invite(a: TestApp): Promise<{ path: string; email: string }> {
    const admin = await signInAs(t.db, await createUser(t.db, { roles: ['license_admin'] }));
    const c = await createCustomer(t.db, { name: `Signup Org ${++n}` });
    const email = `invitee${n}@example.org`;
    const res = await callJson(a, 'memberAdd', { as: admin, params: { id: c.id }, body: { email } });
    expect(res.status).toBe(200);
    return { path: new URL(res.body.inviteUrl).pathname, email };
  }

  async function start(a: TestApp, next: string, signup = '1'): Promise<{ url: URL; res: Response }> {
    const res = await a.fetch(`/api/v1/auth/login?${new URLSearchParams({ next, signup }).toString()}`);
    expect(res.status).toBe(302);
    return { url: new URL(res.headers.get('location')!), res };
  }

  const isOrdinary = (url: URL): void => {
    expect(url.pathname).toBe('/application/o/license-portal/auth');
    expect(requests).toHaveLength(0);
  };

  test('opens the flow for invitations with an invitation for the address, and ends on the invite page', async () => {
    const a = app();
    expect(((await (await a.fetch('/api/v1/auth/config')).json()) as AuthConfig).signUp).toBe(true);
    const i = await invite(a);
    const now = new Date();
    setSystemTime(now);
    const { url, res } = await start(a, i.path);
    expect(url.origin + url.pathname).toBe(`${base}/if/flow/invited/`);
    expect(url.searchParams.get('itoken')).toBe(INVITATION_PK);
    // authentik follows only a relative next.
    const next = url.searchParams.get('next')!;
    expect(next).toMatch(/^\/application\/o\/license-portal\/auth\?/);

    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual([`GET ${base}/api/v3/flows/instances/invited/`, `POST ${base}/api/v3/stages/invitation/invitations/`]);
    for (const r of requests) expect(r).toMatchObject({ auth: `Bearer ${API_TOKEN}`, redirect: 'error' });
    const expires = new Date(now.getTime() + SIGNUP_TTL_MS);
    expect(requests[1]!.body).toEqual({ name: INVITATION_NAME, flow: FLOW_PK, expires: expires.toISOString(), fixed_data: { email: i.email }, single_use: false });

    const cookie = res.headers.getSetCookie().find((c) => c.startsWith('kls_login='))!;
    expect(cookie).toContain('Max-Age=3600');
    const authorize = new URL(next, base);
    const rows = await t.db<{ expires_at: Date }[]>`select expires_at from oidc_logins where state = ${authorize.searchParams.get('state')}`;
    expect(rows[0]!.expires_at.getTime()).toBe(expires.getTime());

    // The registration took 50 minutes: longer than an ordinary sign-in may.
    setSystemTime(new Date(now.getTime() + 50 * 60_000));
    op.user = { sub: 'new-person', email: i.email, email_verified: true };
    const back = await op.authorize(authorize.href);
    const done = await a.fetch(back.pathname + back.search, { headers: { Cookie: cookie.split(';')[0]! } });
    expect(done.status).toBe(302);
    expect(done.headers.get('location')).toBe(i.path);
    setSystemTime();

    // The flow is looked up once.
    await start(a, i.path);
    expect(requests.filter((r) => r.method === 'GET')).toHaveLength(1);
  });

  test('an ordinary sign-in in the same browser does not cut a running sign-up short', async () => {
    const a = app();
    const first = await start(a, (await invite(a)).path);
    const cookie = first.res.headers.getSetCookie()[0]!.split(';')[0]!;
    const second = await a.fetch('/api/v1/auth/login', { headers: { Cookie: cookie } });
    const again = second.headers.getSetCookie()[0]!;
    // The same cookie, so its new lifetime counts for the sign-up too.
    expect(again.split(';')[0]).toBe(cookie);
    expect(again).toContain('Max-Age=3600');
  });

  test('without a flow for invitations the public one opens', async () => {
    const a = app({ flow: 'enroll', invitationFlow: null, apiToken: null });
    const { url } = await start(a, (await invite(a)).path);
    expect(url.pathname).toBe('/if/flow/enroll/');
    expect(url.searchParams.has('itoken')).toBe(false);
    expect(requests).toHaveLength(0);
  });

  test('authentik refusing, failing or answering nonsense: the public flow opens instead', async () => {
    const a = app();
    const i = await invite(a);
    const cases: (() => void)[] = [
      () => (answers.flow = () => new Response('', { status: 404 })),
      () => (answers.invitation = () => Response.json({ detail: 'no' }, { status: 403 })),
      () => (answers.invitation = () => Response.json({ pk: 'x&next=//evil.example' })),
      () => (answers.invitation = () => new Response('<html>')),
      () => (answers.invitation = () => { throw new Error('connection refused'); }),
    ];
    for (const [k, breakIt] of cases.entries()) {
      answers = { flow: () => Response.json({ pk: FLOW_PK }), invitation: () => Response.json({ pk: INVITATION_PK }) };
      breakIt();
      const { url } = await start(a, i.path);
      expect(url.pathname).toBe('/if/flow/enroll/');
      expect(url.searchParams.has('itoken')).toBe(false);
      expect(url.searchParams.get('next')).toContain('/application/o/license-portal/auth?');
      expect((a.log).find('authentik invitation not created; the public sign-up form opens instead')).toHaveLength(k + 1);
    }
    const logged = JSON.stringify((a.log).find('authentik invitation not created; the public sign-up form opens instead'));
    for (const secret of [API_TOKEN, i.email, i.path]) expect(logged).not.toContain(secret);
  });

  test('only an invite that still works starts a sign-up; anything else is an ordinary, short sign-in', async () => {
    const a = app();
    const i = await invite(a);
    for (const next of ['/', '/my/licenses', `/invites/${'x'.repeat(43)}`, `${i.path}/more`, `${i.path}?a=b`, '/invites/short']) isOrdinary((await start(a, next)).url);
    // Not asked for.
    isOrdinary((await start(a, i.path, '')).url);
    // Expired: 14 days later.
    setSystemTime(new Date(Date.now() + 15 * 86_400_000));
    const late = await start(a, i.path);
    isOrdinary(late.url);
    const [row] = await t.db<{ created_at: Date; expires_at: Date }[]>`select created_at, expires_at from oidc_logins where state = ${late.url.searchParams.get('state')}`;
    expect(row!.expires_at.getTime() - row!.created_at.getTime()).toBe(LOGIN_TTL_MS);
  });

  test('without a flow the parameter does nothing', async () => {
    const a = app({ flow: null, invitationFlow: null, apiToken: null });
    isOrdinary((await start(a, (await invite(a)).path)).url);
  });
});
