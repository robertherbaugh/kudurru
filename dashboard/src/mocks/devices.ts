// Managed devices of the mock server (dev-docs/device-agent.md 8.1 and 8.2):
// a small fleet that shows every state, the enrollment links, the setup and the
// reachability check, and the refusals of the server in its own words. Every
// name and address is made up; the addresses are the documentation ranges.
import { http, HttpResponse, type JsonBodyType } from 'msw';
import type {
  DeviceApproval,
  DeviceBatch,
  DeviceCheckResult,
  DeviceEndpointSetting,
  DeviceInfo,
  DeviceProfileRequest,
  DeviceSeats,
  DeviceSetup,
  DeviceStatus,
  DeviceTokenInfo,
  DeviceTokenRequest,
  DeviceUpdate,
} from '../api/types';
import { getPath } from '../lib/settings';
import { parseDuration } from '../lib/format';
import { communityLicense, setPath, type MockDB } from './fixtures';

export interface DevicesMock {
  devices: DeviceInfo[];
  tokens: DeviceTokenInfo[];
  /** What the listener does once devices.enabled is on; off: listeners.devices.address is empty. */
  listener: 'listening' | 'failed' | 'off';
  /** The port of listeners.devices.address. */
  port: number;
  candidates: DeviceSetup['candidates'];
  /** Results of the reachability check by endpoint ID; the default is ok at home and no result from here outside. */
  checks: Record<string, DeviceCheckResult>;
  outside: DeviceSetup['outside'];
  /** Milliseconds by which the clock of the server is ahead of the browser's. */
  clock: number;
  /** The nodes that did not answer (partial). */
  missing: string[];
  /** Milliseconds after which a new link is used by a laptop; null: never. */
  arrivesAfter: number | null;
  /** The code of a waiting browser enrollment. */
  activation: { code: string; hostname: string; platform: DeviceInfo['platform']; address: string } | null;
  /** How often each device's removal code was read (every read is audited). */
  removalCodes: string[];
}

export const DEVICE_STATES = ['fleet', 'new', 'empty', 'nokey', 'lapsed', 'expired', 'invalid', 'notincluded', 'limit', 'listener-failed', 'partial', 'off'] as const;
export type DeviceMockState = (typeof DEVICE_STATES)[number];

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** A sample link: fixed, expired and without a server behind it. */
export const SAMPLE_BUNDLE =
  'kdl1_eyJpIjoiZGM0OTMxNzEtMmRkMy00MjgyLWIwYWItYzFhMGEzMWVhMjZmIiwicCI6WyJzaGEyNTYvWlg5YlcvYUM0UmtmV3dmOUNwUTZKYmgxMlN5SEdoVXhPR0pSSkxJeXZkST0iXSwiZSI6W3siaSI6ImhvbWUiLCJkIjoiaHR0cHM6Ly8xOTIuMC4yLjEwOjg0NDMvZG5zLXF1ZXJ5In1dLCJzIjoia2RlX3Q0bTZ6cXAyaGQ3bl9TQU1QTEUifQ';

function status(now: number, s: Partial<DeviceStatus> & { protection: string }): DeviceStatus {
  return {
    lastSeen: new Date(now - 40_000).toISOString(),
    address: '192.0.2.57',
    transport: 'doh',
    node: 'kudurru-0',
    agentVersion: '0.3.0',
    osVersion: '10.0.26200',
    reason: '',
    since: new Date(now - 5 * HOUR).toISOString(),
    strict: 'off',
    endpoint: 'home',
    endpoints: [],
    gaps: [],
    tamper: [],
    ...s,
  };
}

function device(now: number, d: Partial<DeviceInfo> & Pick<DeviceInfo, 'id' | 'name'>): DeviceInfo {
  const enrolledAt = new Date(now - 20 * DAY).toISOString();
  return {
    displayName: d.name,
    owner: '',
    group: 'default/default',
    state: 'active',
    kind: 'agent',
    platform: 'windows',
    enrolledAt,
    enrolledVia: 'token:c5v2nb7xqd4r',
    approvedBy: '',
    credentials: [{ id: d.id, form: d.kind === 'profile' ? 'path' : 'header', createdAt: d.enrolledAt ?? enrolledAt }],
    uid: `uid-${d.id}`,
    resourceVersion: '1',
    status: null,
    ...d,
  };
}

function fleet(now: number): DeviceInfo[] {
  const at = (ms: number) => new Date(now + ms).toISOString();
  return [
    device(now, {
      id: 'k7q2mfa5xw3c', name: 'danas-laptop', displayName: "Dana's laptop", owner: 'dana', platform: 'windows', enrolledVia: 'token:t4m6zqp2hd7n', enrolledAt: at(-6 * DAY),
      status: status(now, {
        protection: 'protected',
        endpoints: [
          { id: 'home', ok: true, reason: '', checkedAt: at(-5 * HOUR) },
          { id: 'away', ok: true, reason: '', checkedAt: at(-26 * HOUR) },
        ],
        gaps: [
          { from: at(-3 * DAY), to: at(-3 * DAY + 45 * 60_000), reason: 'paused_by_user' },
          { from: at(-30 * HOUR), to: at(-30 * HOUR + 4 * 60_000), reason: 'captive_portal' },
        ],
      }),
    }),
    device(now, {
      id: 'p3xw6rbn2kfa', name: 'sams-macbook', displayName: "Sam's MacBook", owner: 'sam', platform: 'macos',
      status: status(now, {
        protection: 'unprotected', reason: 'server_unreachable', address: '198.51.100.23', osVersion: '26.1', endpoint: '', since: at(-22 * 60_000), lastSeen: at(-22 * 60_000),
        endpoints: [
          { id: 'home', ok: false, reason: 'timeout', checkedAt: at(-22 * 60_000) },
          { id: 'away', ok: false, reason: 'refused', checkedAt: at(-22 * 60_000) },
        ],
      }),
    }),
    device(now, {
      id: 'q5t7ydz3hm2e', name: 'field-tablet-3', displayName: 'Field tablet 3', owner: 'field team', group: 'default/servers', platform: 'windows',
      status: status(now, {
        protection: 'blocked', reason: 'pin_mismatch', strict: 'active', endpoint: '', address: '203.0.113.80', since: at(-3 * HOUR), lastSeen: at(-3 * HOUR),
        tamper: [
          { at: at(-9 * DAY), kind: 'uninstall_refused' },
          { at: at(-2 * DAY), kind: 'dns_settings_changed' },
        ],
      }),
    }),
    device(now, {
      id: 'r2c6vjk4sn7b', name: 'library-pc', displayName: 'Library PC', owner: '', platform: 'linux',
      status: status(now, { protection: 'paused', reason: 'paused_by_user', osVersion: 'Debian 13', address: '192.0.2.61', since: at(-12 * 60_000) }),
    }),
    device(now, {
      id: 'w4h2pgx6af5u', name: 'spare-laptop', displayName: 'Spare laptop', owner: 'dana', state: 'disabled', platform: 'windows',
      status: status(now, { protection: 'unprotected', reason: 'device_disabled', lastSeen: at(-14 * DAY), since: at(-14 * DAY) }),
    }),
    device(now, {
      id: 'z6n3eqb7ot2l', name: 'guest-desk', displayName: 'Guest desk', owner: 'lee', state: 'pending', platform: 'linux', enrolledVia: 'token:c5v2nb7xqd4r', enrolledAt: at(-9 * 60_000), credentials: [], status: null,
    }),
    device(now, {
      id: 'b7u5kis3wd6g', name: 'kiosk-ipad', displayName: 'Kiosk iPad', kind: 'profile', platform: 'other', enrolledVia: 'profile',
      status: status(now, { protection: '', reason: '', agentVersion: '', osVersion: '', strict: '', endpoint: '', transport: 'doh3', address: '192.0.2.70', lastSeen: at(-2 * HOUR), since: undefined }),
    }),
    device(now, { id: 'm2f4xoy6cj3q', name: 'build-server', displayName: 'Build server', platform: 'linux', enrolledVia: 'file', status: null }),
  ];
}

function tokens(now: number): DeviceTokenInfo[] {
  const at = (ms: number) => new Date(now + ms).toISOString();
  const base = { group: 'default/default', owner: '', createdBy: 'admin', requireApproval: false, replaceSameMachine: true, device: '' };
  return [
    { ...base, id: 't4m6zqp2hd7n', description: "Dana's laptop", owner: 'dana', maxUses: 1, uses: 1, expiresAt: at(-6 * DAY + HOUR) },
    { ...base, id: 'c5v2nb7xqd4r', description: 'Office laptops', maxUses: 25, uses: 5, expiresAt: null, requireApproval: true, replaceSameMachine: false },
    { ...base, id: 'h3s7gwa2ye5k', description: '', maxUses: 1, uses: 0, expiresAt: at(-2 * DAY) },
  ];
}

const ENDPOINTS: DeviceEndpointSetting[] = [
  { id: 'home', dns: 'https://192.0.2.10:8443/dns-query', scope: 'lan' },
  { id: 'away', dns: 'https://dns.home.example/dns-query', scope: 'public' },
];

function fixture(): DevicesMock {
  return {
    devices: [],
    tokens: [],
    listener: 'listening',
    port: 8443,
    candidates: [
      { dns: 'https://192.0.2.10:8443/dns-query', source: 'browser' },
      { dns: 'https://dns.home.example:8443/dns-query', source: 'browser' },
    ],
    checks: {},
    outside: { lastSeen: null, endpoint: '' },
    clock: 0,
    missing: [],
    arrivesAfter: null,
    activation: { code: '7QKM2XPA', hostname: "Dana's laptop", platform: 'windows', address: '192.0.2.57' },
    removalCodes: [],
  };
}

let state = fixture();
const timers = new Set<ReturnType<typeof setTimeout>>();

/** The live state, for tests. */
export const mockDevices = (): DevicesMock => state;

/** Devices are off and nobody has added one, as after an installation. */
export function resetDevices(): void {
  for (const t of timers) clearTimeout(t);
  timers.clear();
  state = fixture();
}

/** Puts the server in one of the states that `?mockDevices=` names. */
export function setDeviceState(db: MockDB, which: DeviceMockState, now = Date.now()): void {
  resetDevices();
  const on = () => {
    setPath(db.settings, 'devices.enabled', true);
    setPath(db.settings, 'devices.instance', 'dc493171-2dd3-4282-b0ab-c1a0a31ea26f');
    setPath(db.settings, 'devices.endpoints', structuredClone(ENDPOINTS));
  };
  const enrolled = () => {
    on();
    state.devices = fleet(now);
    state.tokens = tokens(now);
    state.outside = { lastSeen: new Date(now - 26 * HOUR).toISOString(), endpoint: 'away' };
  };
  const licensed = () => ({ ...db.license, state: 'active' as const, devices: 100 });
  switch (which) {
    case 'new':
      return;
    case 'empty':
      on();
      return;
    case 'nokey':
      db.license = communityLicense();
      return;
    case 'notincluded':
      db.license = { ...licensed(), plan: 'business', licensee: 'Example Company', features: db.license.features.filter((f) => f !== 'devices'), devices: 0 };
      return;
    case 'lapsed':
      db.license = communityLicense();
      break;
    case 'expired':
      db.license = { ...communityLicense(), state: 'expired', plan: 'personal', licensee: 'Example Household' };
      break;
    case 'invalid':
      db.license = { ...communityLicense(), state: 'invalid', error: 'license key is signed with a key this build does not trust' };
      break;
    case 'limit':
      db.license = { ...licensed(), devices: fleet(now).filter((d) => d.state !== 'pending').length };
      break;
    case 'listener-failed':
      enrolled();
      state.listener = 'failed';
      return;
    case 'partial':
      enrolled();
      state.missing = ['kudurru-1'];
      return;
    case 'off':
      enrolled();
      setPath(db.settings, 'devices.enabled', false);
      return;
    case 'fleet':
      break;
  }
  enrolled();
}

/** Gives some rows of the query log to two devices, so that the Clients page and the log show them. */
export function seedDeviceQueries(db: MockDB): void {
  db.queries.forEach((q, i) => {
    if (i % 9 === 3) q.client = { ip: i % 2 ? '192.0.2.57' : '198.51.100.90', name: 'device:danas-laptop', group: 'default/default' };
    else if (i % 23 === 7) q.client = { ip: '192.0.2.61', name: 'device:library-pc', group: 'default/default' };
  });
}

/** What a laptop does with a link: it takes one use and appears in the list. */
export function enrollWith(tokenID: string, d: Partial<DeviceInfo> = {}): DeviceInfo {
  const t = state.tokens.find((x) => x.id === tokenID);
  if (!t) throw new Error(`no token ${tokenID}`);
  t.uses += 1;
  const now = Date.now();
  const existing = t.device ? state.devices.find((x) => x.id === t.device) : undefined;
  if (existing) {
    // The record keeps how and when it was made; only the credential is new (ee/devices enrollAgain).
    existing.credentials = [{ id: 'n4w7credenti', form: 'header', createdAt: new Date(now).toISOString() }];
    existing.status = status(now, { protection: 'protected' });
    existing.resourceVersion = String(Number(existing.resourceVersion) + 1);
    return existing;
  }
  const next = device(now, {
    id: 'x5g2laptopab',
    name: 'new-laptop',
    displayName: 'New laptop',
    owner: t.owner,
    group: t.group,
    enrolledVia: `token:${tokenID}`,
    enrolledAt: new Date(now).toISOString(),
    state: t.requireApproval ? 'pending' : 'active',
    status: t.requireApproval ? null : status(now, { protection: 'protected', since: new Date(now).toISOString(), lastSeen: new Date(now).toISOString() }),
    ...d,
  });
  state.devices.push(next);
  return next;
}

// ---------------------------------------------------------------------------
// The license, by the rules of ee/devices

export function seats(db: MockDB): DeviceSeats {
  const l = db.license;
  const inUse = state.devices.filter((d) => d.state !== 'pending').length;
  const limit = l.features.includes('devices') ? l.devices : 0;
  if (l.state === 'expired' || l.state === 'invalid') return { allowed: false, inUse, limit: 0, reason: l.state };
  if (l.state === 'community') return { allowed: false, inUse, limit: 0, reason: 'no_license' };
  if (limit === 0) return { allowed: false, inUse, limit, reason: 'not_included' };
  return { allowed: true, inUse, limit, reason: inUse >= limit ? 'limit_reached' : '' };
}

type Guard = (request: Request, resource: string, verb: string) => Response | null;

function reply(body: object, init?: ResponseInit) {
  return HttpResponse.json({ ...body, took_ms: 1.2 } as JsonBodyType, init);
}

function fail(status: number, key: string, message: string, hint?: string) {
  return HttpResponse.json({ error: { key, message, ...(hint ? { hint } : {}) }, took_ms: 0.4 }, { status });
}

const NO_SEAT = () => fail(402, 'license_required', 'the current license does not permit another managed device', 'add a license key that covers more devices; enrolled devices keep working');

export function devicesHandlers(guard: Guard, db: () => MockDB) {
  const B = '*/api/v1/devices';
  const setting = <T>(path: string, fallback: T): T => (getPath(db().settings, `devices.${path}`) as T | undefined) ?? fallback;
  const enabled = () => setting<boolean>('enabled', false);
  const endpoints = () => setting<DeviceEndpointSetting[] | null>('endpoints', []) ?? [];
  const byID = (id: unknown) => state.devices.find((d) => d.id === id);
  const groupExists = (ref: string) => db().groups.some((g) => `${g.metadata.namespace ?? 'default'}/${g.metadata.name}` === ref);
  const touch = (d: DeviceInfo) => {
    d.resourceVersion = String(Number(d.resourceVersion) + 1);
    return reply(d);
  };
  const warnings = (group?: string) => {
    if (endpoints().some((e) => e.scope === 'public')) return [];
    const closed = db().groups.some((g) => g.spec.devices?.failMode === 'closed' && (!group || `${g.metadata.namespace ?? 'default'}/${g.metadata.name}` === group));
    return [
      closed && group
        ? { key: 'closed_without_public_endpoint', message: 'This group answers no names without the server, and no endpoint is public: away from home its devices have no DNS at all.' }
        : { key: 'no_public_endpoint', message: "Away from home devices use the local network's DNS without filtering." },
    ];
  };
  const listenerState = (): DeviceSetup['listener'] => {
    if (state.listener === 'off') return { state: 'off', address: '', error: '', http3: false };
    const address = `0.0.0.0:${state.port}`;
    if (!enabled()) return { state: 'off', address, error: '', http3: false };
    return state.listener === 'failed'
      ? { state: 'failed', address, error: `listen tcp ${address}: bind: address already in use`, http3: false }
      : { state: 'listening', address, error: '', http3: false };
  };

  return [
    http.get(B, ({ request }) => {
      const g = guard(request, 'devices', 'read');
      if (g) return g;
      const p = new URL(request.url).searchParams;
      const q = (p.get('q') ?? '').toLowerCase();
      const all = state.devices
        .filter((d) => (!p.get('state') || d.state === p.get('state')) && (!p.get('group') || d.group === p.get('group')))
        .filter((d) => !q || [d.id, d.name, d.displayName, d.owner].some((v) => v.toLowerCase().includes(q)))
        .sort((a, b) => a.name.localeCompare(b.name));
      const after = p.get('continue');
      const limit = Number(p.get('limit') ?? '100');
      const rest = after ? all.filter((d) => d.name > after) : all;
      const items = rest.slice(0, limit);
      const nodes = db().nodes.map((n) => (state.missing.includes(n.name) ? { node: n.name, ok: false, error: 'no answer within 2s' } : { node: n.name, ok: true }));
      return reply({ items, ...(rest.length > limit ? { continue: items.at(-1)?.name } : {}), enrollment: seats(db()), nodes, partial: state.missing.length > 0 });
    }),

    // Before /devices/:id, which would also match these words.
    http.get(`${B}/tokens`, ({ request }) => guard(request, 'devices', 'read') ?? reply({ items: state.tokens, continue: '' })),
    http.post(`${B}/tokens`, async ({ request }) => {
      const g = guard(request, 'devices', 'enroll');
      if (g) return g;
      const body = (await request.json()) as DeviceTokenRequest;
      if (!enabled()) return fail(409, 'conflict', 'managed devices are off', 'set devices.enabled, or use Add a device on the Devices page');
      if (!endpoints().length) return fail(409, 'conflict', 'devices.endpoints is empty, so a device would not find this server', 'add the address of this server, or use Add a device on the Devices page');
      let target: DeviceInfo | undefined;
      if (body.device) {
        if (body.group !== undefined || body.owner !== undefined || body.maxUses !== undefined || body.requireApproval !== undefined || body.replaceSameMachine !== undefined) {
          return fail(400, 'invalid', 'device: group, owner, maxUses, requireApproval and replaceSameMachine must be absent; the device keeps what it has');
        }
        target = byID(body.device);
        if (!target) return fail(404, 'not_found', 'no such device');
        if (target.kind !== 'agent') return fail(409, 'conflict', 'this device uses a native profile and has no agent', 'revoke it and create a new profile');
        if (target.state === 'disabled') return fail(409, 'conflict', 'this device is disabled', 'enable it first');
      } else if (!seats(db()).allowed) return NO_SEAT();
      if (body.group && !groupExists(body.group)) return fail(400, 'invalid', `group: ${body.group} does not exist`);
      if (body.expiresIn === 'never' && body.maxUses === undefined) return fail(400, 'invalid', 'maxUses: required for a token that never expires');
      const maxUses = body.maxUses ?? 1;
      const id = target ? 'j6r3connecta' : state.tokens.some((t) => t.id === 'v7d4newtoken') ? 'v7d4newtokeb' : 'v7d4newtoken';
      const info: DeviceTokenInfo = {
        id,
        description: body.description ?? '',
        group: target?.group ?? body.group ?? setting('defaultGroup', 'default/default'),
        owner: body.owner ?? '',
        createdBy: 'admin',
        maxUses,
        uses: 0,
        expiresAt: body.expiresIn === 'never' ? null : new Date(Date.now() + state.clock + parseDuration(body.expiresIn ?? '1h') * 1000).toISOString(),
        requireApproval: body.requireApproval ?? false,
        replaceSameMachine: body.replaceSameMachine ?? maxUses === 1,
        device: target?.id ?? '',
      };
      state.tokens = [...state.tokens.filter((t) => t.id !== id), info];
      if (state.arrivesAfter !== null) {
        const timer = setTimeout(() => {
          timers.delete(timer);
          if (!state.tokens.includes(info)) return;
          enrollWith(id, state.devices.some((d) => d.name === 'danas-laptop') ? {} : { name: 'danas-laptop', displayName: "Dana's laptop" });
        }, state.arrivesAfter);
        timers.add(timer);
      }
      const link = `kudurru-agent://enroll#${SAMPLE_BUNDLE}`;
      return reply(
        {
          ...info,
          secret: 'kde_t4m6zqp2hd7n_SAMPLE',
          bundle: SAMPLE_BUNDLE,
          link,
          commands: {
            linux: `printf %s '${link}' | sudo kudurru-agent enroll -`,
            macos: `printf %s '${link}' | sudo '/Library/Kudurru Agent/kudurru-agent' enroll -`,
            windows: `'${link}' | & "$env:ProgramFiles\\Kudurru Agent\\kudurru-agent.exe" enroll -`,
            msi: `msiexec /i kudurru-agent_0.3.0_windows_x64_unsigned.msi /qn ENROLL_LINK="${SAMPLE_BUNDLE}"`,
          },
          warnings: warnings(info.group),
        },
        { status: 201 },
      );
    }),
    http.delete(`${B}/tokens/:id`, ({ request, params }) => {
      const g = guard(request, 'devices', 'enroll');
      if (g) return g;
      if (!state.tokens.some((t) => t.id === params.id)) return fail(404, 'not_found', 'no such enrollment token');
      state.tokens = state.tokens.filter((t) => t.id !== params.id);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post(`${B}/profiles`, async ({ request }) => {
      const g = guard(request, 'devices', 'enroll');
      if (g) return g;
      const body = (await request.json()) as DeviceProfileRequest;
      const e = endpoints().find((x) => x.id === body.endpoint);
      // auto means a public certificate where the agent API is somewhere else (internal/config DeviceEndpoints).
      const isPublic = e?.trust === 'webpki' || ((e?.trust ?? 'auto') === 'auto' && !!e?.api && new URL(e.api).origin !== new URL(e.dns).origin);
      if (!e || !isPublic) return fail(409, 'conflict', `${body.endpoint} is not an endpoint with trust webpki`, 'systems accept a profile only with a certificate of a public authority');
      const s = seats(db());
      if (!s.allowed || s.reason) return NO_SEAT();
      const name = body.displayName.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40) || 'device';
      const d = device(Date.now(), {
        id: 'y3k6profilea', name, displayName: body.displayName, owner: body.owner ?? '', group: body.group ?? 'default/default', kind: 'profile', platform: body.platform === 'windows' ? 'windows' : 'other', enrolledVia: 'profile', enrolledAt: new Date().toISOString(),
      });
      state.devices.push(d);
      const url = `${e.dns}/kdd-y3k6profilea-sample`;
      return reply(
        body.platform === 'apple'
          ? { device: d, filename: `${name}.mobileconfig`, contentType: 'application/x-apple-aspen-config', contentBase64: btoa(`<?xml version="1.0" encoding="UTF-8"?>\n<!-- sample profile for ${name} -->\n`), template: '', addresses: [], instructions: '' }
          : {
              device: d, filename: '', contentType: '', contentBase64: '', template: url, addresses: ['192.0.2.10'],
              instructions: `netsh dnsclient add encryption server=192.0.2.10 dohtemplate=${url} autoupgrade=yes udpfallback=no`,
            },
        { status: 201 },
      );
    }),
    http.get(`${B}/setup`, ({ request }) => {
      const g = guard(request, 'devices', 'read');
      if (g) return g;
      const saved = String(setting('instance', '') ?? '');
      return reply({
        enabled: enabled(),
        listener: listenerState(),
        endpoints: endpoints().map((e) => ({ api: '', addresses: [], trust: 'auto', ...e })),
        candidates: state.candidates.map((c) => ({ ...c, dns: c.dns.replace(':8443/', `:${state.port}/`) })),
        pins: ['sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI='],
        enrollment: seats(db()),
        warnings: enabled() && endpoints().length ? warnings() : [],
        outside: state.outside,
        bundle: setting<boolean>('enrollment.browser', false) && endpoints().length ? SAMPLE_BUNDLE : '',
        instance: saved || 'dc493171-2dd3-4282-b0ab-c1a0a31ea26f',
        instanceSaved: saved !== '',
      });
    }),
    http.post(`${B}/setup/check`, async ({ request }) => {
      const g = guard(request, 'settings', 'write');
      if (g) return g;
      const body = (await request.json()) as { endpoints?: DeviceEndpointSetting[] };
      return reply({
        results: (body.endpoints ?? endpoints()).map(
          (e): DeviceCheckResult =>
            state.checks[e.id] ??
            (e.scope === 'lan'
              ? { id: e.id, result: 'ok', inconclusive: false }
              : { id: e.id, result: 'unreachable', inconclusive: true, hint: "Turn off Wi-Fi on the laptop and use a phone's hotspot. The agent reports the result." }),
        ),
      });
    }),
    http.get(`${B}/own`, ({ request }) => {
      const g = guard(request, 'devices', 'own');
      if (g) return g;
      const name = db().session?.user.username;
      return reply({ items: state.devices.filter((d) => d.owner === name), continue: '' });
    }),
    http.delete(`${B}/own/:id`, ({ request, params }) => {
      const g = guard(request, 'devices', 'own');
      if (g) return g;
      const d = state.devices.find((x) => x.id === params.id && x.owner === db().session?.user.username);
      if (!d) return fail(404, 'not_found', 'no such device');
      if (d.state === 'disabled') return fail(409, 'conflict', 'this device is disabled', 'ask an administrator to remove it');
      state.devices = state.devices.filter((x) => x !== d);
      return new HttpResponse(null, { status: 204 });
    }),
    ...(['/activation/lookup', '/activation'] as const).map((path) =>
      http.post(`${B}${path}`, async ({ request }) => {
        const g = guard(request, 'devices', 'own');
        if (g) return g;
        const { code } = (await request.json()) as { code: string };
        const a = state.activation;
        if (!a || code.toUpperCase().replace(/[^A-Z0-9]/g, '') !== a.code) return fail(404, 'not_found', 'no device waits with this code', 'check the code; it is valid for ten minutes');
        if (path === '/activation/lookup') {
          return reply({ hostname: a.hostname, platform: a.platform, address: a.address, createdAt: new Date(Date.now() - 60_000).toISOString(), expiresAt: new Date(Date.now() + 9 * 60_000).toISOString() });
        }
        const s = seats(db());
        if (!s.allowed || s.reason) return NO_SEAT();
        const d = device(Date.now(), { id: 'g2l5browsera', name: 'danas-new-laptop', displayName: a.hostname, platform: a.platform, owner: db().session?.user.username ?? '', enrolledVia: 'browser', state: 'pending' });
        state.devices.push(d);
        state.activation = null;
        return reply(d);
      }),
    ),
    http.post(`${B}/batch`, async ({ request }) => {
      const body = (await request.json()) as DeviceBatch;
      const g = guard(request, 'devices', 'write') ?? (body.action === 'approve' ? guard(request, 'devices', 'approve') : body.action === 'revoke' ? guard(request, 'devices', 'delete') : null);
      if (g) return g;
      const success: { item: string }[] = [];
      const errors: { item: string; error: string }[] = [];
      for (const { id, uid } of body.items) {
        const d = byID(id);
        const s = seats(db());
        if (!d || d.uid !== uid) errors.push({ item: id, error: 'no such device' });
        else if (d.enrolledVia === 'file') errors.push({ item: id, error: 'this device comes from a file on the server; change it there' });
        else if (body.action === 'approve' && (!s.allowed || s.reason)) errors.push({ item: id, error: 'the current license does not permit another managed device' });
        else {
          if (body.action === 'revoke') state.devices = state.devices.filter((x) => x !== d);
          else if (body.action === 'move') d.group = body.group ?? d.group;
          else d.state = body.action === 'disable' ? 'disabled' : 'active';
          d.resourceVersion = String(Number(d.resourceVersion) + 1);
          success.push({ item: id });
        }
      }
      return reply({ processed: { success, errors } });
    }),

    http.get(`${B}/:id`, ({ request, params }) => {
      const g = guard(request, 'devices', 'read');
      if (g) return g;
      const d = byID(params.id);
      return d ? reply(d) : fail(404, 'not_found', 'no such device');
    }),
    http.patch(`${B}/:id`, async ({ request, params }) => {
      const g = guard(request, 'devices', 'write');
      if (g) return g;
      const d = byID(params.id);
      if (!d) return fail(404, 'not_found', 'no such device');
      const body = (await request.json()) as DeviceUpdate;
      if (body.uid !== d.uid || body.resourceVersion !== d.resourceVersion) return fail(409, 'conflict', 'the device changed since it was read', 'read it again');
      if (d.enrolledVia === 'file') return fail(409, 'managed_by', 'this device comes from a file on the server', 'change it in the file');
      if (body.name && state.devices.some((x) => x !== d && x.name === body.name)) return fail(409, 'conflict', `the name ${body.name} is taken`);
      if (body.group && !groupExists(body.group)) return fail(400, 'invalid', `group: ${body.group} does not exist`);
      const { uid: _uid, resourceVersion: _rv, ...change } = body;
      Object.assign(d, change);
      return touch(d);
    }),
    http.delete(`${B}/:id`, ({ request, params }) => {
      const g = guard(request, 'devices', 'delete');
      if (g) return g;
      if (!byID(params.id)) return fail(404, 'not_found', 'no such device');
      state.devices = state.devices.filter((d) => d.id !== params.id);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post(`${B}/:id/approve`, async ({ request, params }) => {
      const g = guard(request, 'devices', 'approve');
      if (g) return g;
      const d = byID(params.id);
      if (!d) return fail(404, 'not_found', 'no such device');
      const s = seats(db());
      if (!s.allowed || s.reason) return NO_SEAT();
      const { uid: _uid, ...change } = (await request.json()) as DeviceApproval;
      Object.assign(d, change, { state: 'active', approvedBy: db().session?.user.username ?? '' });
      return touch(d);
    }),
    http.get(`${B}/:id/removal-code`, ({ request, params }) => {
      const g = guard(request, 'devices', 'write');
      if (g) return g;
      const d = byID(params.id);
      if (!d) return fail(404, 'not_found', 'no such device');
      state.removalCodes.push(d.id);
      return reply({ code: 'YQTPC-WDH5Z' });
    }),
  ];
}
