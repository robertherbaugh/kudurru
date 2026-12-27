// The Go node oracle (design spec §10): keys the server signs (the golden
// seed as signer, the trusted dir goldenTrustedKeysDir()) are handed to the
// node's own code (golden/nodestatus.go: license.New, Set, Status) at chosen
// instants. The node must report active, grace and expired exactly where
// the portal's licenseState says so (whole seconds, exp and exp + 30 days),
// print the chosen expiresOn as "expires" (what `kudurru license status`
// shows) and grant the nodes, devices and features the portal issued: the
// portal's deviceLimitOf and the node's Claims.DeviceLimit agree, also on
// keys the portal would never sign. Skips without
// Go unless REQUIRE_GO=1, which makes a missing Go a failure.
import { beforeAll, describe, expect, test } from 'bun:test';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { deviceLimitOf, FEATURES, GRACE_SECONDS, licenseState, PERSONAL_DEVICES, type LicenseState, type Plan } from '../../shared/catalog';
import { addDays, expFor, graceEndsOn } from '../../shared/dates';
import { claimsFor, type KeyTerms } from '../licensing/claims';
import { base64url, encodeClaims, encodeHeader, importSigningKey, verify, VerifyError } from '../licensing/jws';
import { loadSigning } from '../licensing/keyring';
import type { Signer } from '../licensing/types';
import { silentLogger } from '../log';
import { GOLDEN, GOLDEN_VECTORS, goldenTrustedKeysDir, testConfig } from './fixtures';

const REPO_ROOT = join(import.meta.dir, '..', '..', '..');
const GO = Bun.which('go') ?? (existsSync('/usr/local/go/bin/go') ? '/usr/local/go/bin/go' : null);
const requireGo = process.env.REQUIRE_GO === '1';

if (!GO && requireGo) throw new Error('REQUIRE_GO=1 but no go binary was found (PATH or /usr/local/go/bin/go)');
if (!GO) console.warn('go is not installed: the node oracle tests are skipped (REQUIRE_GO=1 fails instead).');

/** What nodestatus.go prints per case (license.Status plus the CLI's dates). */
interface NodeStatus {
  state: 'community' | 'active' | 'grace' | 'expired' | 'invalid';
  plan?: string;
  licensee?: string;
  id?: string;
  nodes: number;
  /** The effective device limit; 0 means none. */
  devices: number;
  features: string[];
  policyLimit: number;
  expires?: string;
  graceEnds?: string;
  error?: string;
  setError?: string;
}

/** Runs the oracle once for every case (one `go run`, so one compile). */
async function nodeStatus(cases: { key: string; now: number }[]): Promise<NodeStatus[]> {
  const proc = Bun.spawn([GO!, 'run', './license-server/server/test/golden/nodestatus.go', '-trusted', goldenTrustedKeysDir()], {
    cwd: REPO_ROOT,
    stdin: new Blob([JSON.stringify(cases)]),
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [out, err, code] = await Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text(), proc.exited]);
  if (code !== 0) throw new Error(`nodestatus.go exited ${code}: ${err}`);
  return JSON.parse(out) as NodeStatus[];
}

/** The node's state for the portal's (expiring is active on a node; withdrawn is the portal's own record). */
function nodeStateOf(s: LicenseState): NodeStatus['state'] {
  return s === 'expiring' ? 'active' : (s as NodeStatus['state']);
}

describe.skipIf(!GO)('Go node oracle', () => {
  let signer: Signer;
  beforeAll(async () => {
    const signing = await loadSigning(testConfig(), silentLogger);
    signer = signing.signer!;
  });

  const signedAt = new Date('2026-10-12T09:30:00Z');
  // Without a device number and outside Enterprise: neither devices nor branding.
  const standardFeatures = FEATURES.filter((f) => f.key !== 'branding' && f.key !== 'devices').map((f) => f.key);
  const allFeatures = FEATURES.map((f) => f.key);
  // Every personal key covers managed devices, whatever its feature list says
  // (dev-docs/device-agent.md 10.1). Other plans need a device number for them.
  const personalFeatures: string[] = [...standardFeatures, 'devices'];
  const keys: { name: string; terms: KeyTerms; features: string[]; devices: number }[] = [
    { name: 'personal', terms: { licensee: 'Homelab Hank', plan: 'personal', nodes: 3, devices: null, features: null, expiresOn: addDays('2026-10-12', 365) }, features: personalFeatures, devices: 100 },
    { name: 'business subset', terms: { licensee: 'AT&T <Labs>', plan: 'business', nodes: 25, devices: null, features: ['rbac', 'oidc'], expiresOn: '2028-02-29' }, features: ['oidc', 'rbac'], devices: 0 },
    { name: 'business unrestricted', terms: { licensee: 'Business', plan: 'business', nodes: 25, devices: null, features: null, expiresOn: '2028-02-29' }, features: standardFeatures, devices: 0 },
    { name: 'enterprise unrestricted', terms: { licensee: 'Enterprise', plan: 'enterprise', nodes: 25, devices: null, features: null, expiresOn: '2028-02-29' }, features: allFeatures.filter((f) => f !== 'devices'), devices: 0 },
    { name: 'enterprise branding', terms: { licensee: 'Enterprise', plan: 'enterprise', nodes: 25, devices: null, features: ['branding'], expiresOn: '2028-02-29' }, features: ['branding'], devices: 0 },
    { name: 'enterprise subset', terms: { licensee: 'Enterprise', plan: 'enterprise', nodes: 25, devices: null, features: ['oidc'], expiresOn: '2028-02-29' }, features: ['oidc'], devices: 0 },
    { name: 'trial', terms: { licensee: 'Zo\u00eb \u6771\u4eac', plan: 'trial', nodes: 1, devices: null, features: null, expiresOn: addDays('2026-10-12', 60) }, features: standardFeatures, devices: 0 },
    { name: 'enterprise with devices', terms: { licensee: 'Enterprise', plan: 'enterprise', nodes: 25, devices: 500, features: null, expiresOn: '2028-02-29' }, features: allFeatures, devices: 500 },
    { name: 'business list and devices', terms: { licensee: 'Business', plan: 'business', nodes: 25, devices: 40, features: ['oidc', 'devices'], expiresOn: '2028-02-29' }, features: ['oidc', 'devices'], devices: 40 },
    { name: 'trial with devices', terms: { licensee: 'Trial', plan: 'trial', nodes: 1, devices: 10, features: null, expiresOn: addDays('2026-10-12', 60) }, features: [...standardFeatures, 'devices'], devices: 10 },
  ];

  test(
    'active, grace and expired at the exact instants, the expiry printed as chosen, nodes, devices and features as issued',
    async () => {
      const cases: { key: string; now: number; expected: LicenseState; terms: KeyTerms; features: string[]; devices: number }[] = [];
      for (const k of keys) {
        const key = await signer.sign(claimsFor('lic_ORACLEtest01', k.terms, signedAt));
        const exp = expFor(k.terms.expiresOn);
        for (const now of [Math.floor(signedAt.getTime() / 1000), exp - 1, exp, exp + GRACE_SECONDS - 1, exp + GRACE_SECONDS, exp + GRACE_SECONDS + 86_400]) {
          cases.push({ key, now, expected: licenseState(exp, false, new Date(now * 1000)), terms: k.terms, features: k.features, devices: k.devices });
        }
      }
      const results = await nodeStatus(cases.map((c) => ({ key: c.key, now: c.now })));
      expect(results).toHaveLength(cases.length);
      results.forEach((r, i) => {
        const c = cases[i]!;
        const where = `${c.terms.plan} at ${new Date(c.now * 1000).toISOString()}`;
        expect({ where, setError: r.setError ?? null }).toEqual({ where, setError: null });
        expect({ where, state: r.state }).toEqual({ where, state: nodeStateOf(c.expected) });
        expect(r.expires).toBe(c.terms.expiresOn);
        expect(r.licensee).toBe(c.terms.licensee);
        expect(r.plan).toBe(c.terms.plan);
        if (r.state === 'expired') {
          // The free limits: one node, one policy (the seeded default), no feature.
          expect(r.nodes).toBe(1);
          expect(r.devices).toBe(0);
          expect(r.features).toEqual([]);
          expect(r.policyLimit).toBe(1);
        } else {
          expect(r.nodes).toBe(c.terms.nodes);
          expect({ where, devices: r.devices }).toEqual({ where, devices: c.devices });
          expect(deviceLimitOf(c.terms)).toBe(r.devices);
          expect([...r.features].sort()).toEqual([...c.features].sort());
          expect(r.policyLimit).toBe(0);
        }
        if (r.state === 'grace') expect(r.graceEnds).toBe(graceEndsOn(c.terms.expiresOn));
      });
      // The boundaries themselves: the last second of the expiry day is still active, its end starts grace.
      expect(results[1]!.state).toBe('active');
      expect(results[2]!.state).toBe('grace');
      expect(results[4]!.state).toBe('expired');
    },
    180_000,
  );

  test(
    'imported explicit branding never grants it to Personal, Business or Trial',
    async () => {
      // A raw token bypasses the portal's signing policy to test the node's
      // independent entitlement gate and compatibility of imported keys.
      const key = await importSigningKey(new Uint8Array(Buffer.from(GOLDEN.seed, 'base64')));
      const cases: { key: string; now: number }[] = [];
      const exp = expFor('2026-11-12');
      for (const plan of ['personal', 'business', 'trial'] as const) {
        const claims = claimsFor('lic_IMPORTbranding', { licensee: plan, plan, nodes: 1, devices: null, features: ['branding', 'oidc'], expiresOn: '2026-11-12' }, signedAt);
        const input = `${base64url(encodeHeader(GOLDEN.kid))}.${base64url(encodeClaims(claims))}`;
        const token = `${input}.${base64url(new Uint8Array(await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(input))))}`;
        expect((await verify(token, new Map([[GOLDEN.kid, GOLDEN.publicKey]]))).claims.features).toEqual(['branding', 'oidc']);
        for (const now of [Math.floor(signedAt.getTime() / 1000), exp, exp + GRACE_SECONDS]) cases.push({ key: token, now });
      }
      const results = await nodeStatus(cases);
      expect(results).toHaveLength(cases.length);
      results.forEach((r, i) => {
        expect(r.setError).toBeUndefined();
        expect(r.state).toBe((['active', 'grace', 'expired'] as const)[i % 3]!);
        // The first three cases are the personal key, which always covers devices.
        const features = i < 3 ? ['oidc', 'devices'] : ['oidc'];
        expect(r.features).toEqual(i % 3 === 2 ? [] : features);
      });
    },
    180_000,
  );

  test(
    'portal and node read the device number of any key alike, also of keys the portal never signs',
    async () => {
      // Signed here with the raw encoder: the portal's policy and signer
      // refuse a number in a personal key and a number that contradicts the
      // features, but a key signed by hand (licensegen) may carry either.
      const key = await importSigningKey(new Uint8Array(Buffer.from(GOLDEN.seed, 'base64')));
      const ring = new Map([[GOLDEN.kid, GOLDEN.publicKey]]);
      const table: [plan: Plan, devices: number | undefined, features: string[] | undefined, limit: number][] = [
        ['personal', undefined, undefined, 100],
        ['personal', undefined, ['oidc'], 100],
        ['personal', undefined, ['oidc', 'devices'], 100],
        ['personal', 5, undefined, 100],
        ['personal', 5, ['oidc'], 100],
        ['personal', 100, undefined, 100],
        ['personal', 250, undefined, 250],
        ['personal', 250, ['oidc'], 250],
        ...(['business', 'enterprise', 'trial'] as const).flatMap((plan): [Plan, number | undefined, string[] | undefined, number][] => [
          [plan, undefined, undefined, 0],
          [plan, undefined, ['devices'], 0],
          [plan, undefined, ['oidc'], 0],
          [plan, 1, undefined, 1],
          [plan, 40, undefined, 40],
          [plan, 40, ['devices', 'oidc'], 40],
          [plan, 40, ['oidc'], 0],
          [plan, 40, [], 40],
          [plan, 40, ['teleport'], 0],
        ]),
      ];
      const at = Math.floor(signedAt.getTime() / 1000);
      const cases: { key: string; now: number }[] = [];
      for (const [plan, devices, features] of table) {
        const payload = JSON.stringify({ jti: 'lic_DEVICES', iss: 'kudurru', sub: 'x', plan, nodes: 1, devices, features, iat: at, exp: at + 86_400 });
        const input = `${base64url(encodeHeader(GOLDEN.kid))}.${base64url(payload)}`;
        cases.push({ key: `${input}.${base64url(new Uint8Array(await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(input))))}`, now: at });
      }
      const results = await nodeStatus(cases);
      expect(results).toHaveLength(table.length);
      for (const [i, [plan, devices, features, limit]] of table.entries()) {
        const what = { plan, devices: devices ?? null, features: features ?? null };
        const { claims } = await verify(cases[i]!.key, ring);
        const portal = deviceLimitOf({ plan: claims.plan, devices: claims.devices ?? null, features: claims.features ?? null });
        expect({ ...what, node: results[i]!.devices, portal, feature: results[i]!.features.includes('devices') }).toEqual({ ...what, node: limit, portal: limit, feature: limit > 0 });
      }
      expect(PERSONAL_DEVICES).toBe(100);
    },
    180_000,
  );

  test(
    'the TypeScript verifier accepts and refuses exactly what the node does',
    async () => {
      const key = await importSigningKey(new Uint8Array(Buffer.from(GOLDEN.seed, 'base64')));
      const sign = async (header: string, payload: string): Promise<string> => {
        const input = `${base64url(header)}.${base64url(payload)}`;
        return `${input}.${base64url(new Uint8Array(await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(input))))}`;
      };
      const H = encodeHeader(GOLDEN.kid);
      const P = (body: string) => `{"jti":"lic_x","iss":"kudurru","sub":"s","plan":"business",${body}}`;
      const golden = GOLDEN_VECTORS[0]!.key;
      const cases: [string, string][] = [
        ...GOLDEN_VECTORS.map((v): [string, string] => [v.name, v.key]),
        ['wrapped with Go whitespace', ` ${golden.slice(0, 50)}\n${golden.slice(50, 100)}\u00a0${golden.slice(100)}\u0085\t`],
        ['a BOM in front', `\ufeff${golden}`],
        ['padding', `${golden}==`],
        ['a tampered signature', golden.slice(0, -3) + (golden.endsWith('AAA') ? 'BBB' : 'AAA')],
        ['an unknown kid', await sign(encodeHeader('kudurru-2099-1'), P('"nodes":1,"iat":0,"exp":1'))],
        ['alg Ed25519', await sign(`{"alg":"Ed25519","kid":"${GOLDEN.kid}"}`, P('"nodes":1,"iat":0,"exp":1'))],
        ['header order and extra fields', await sign(`{"x":1,"kid":"${GOLDEN.kid}","alg":"EdDSA"}`, P('"nodes":1,"iat":0,"exp":1'))],
        ['crit', await sign(`{"alg":"EdDSA","crit":["exp"],"kid":"${GOLDEN.kid}"}`, P('"nodes":1,"iat":0,"exp":1'))],
        ['kid not a string', await sign('{"alg":"EdDSA","kid":1}', P('"nodes":1,"iat":0,"exp":1'))],
        ['nodes 1e3', await sign(H, P('"nodes":1e3,"iat":0,"exp":1'))],
        ['nodes 3.0', await sign(H, P('"nodes":3.0,"iat":0,"exp":1'))],
        ['nodes "3"', await sign(H, P('"nodes":"3","iat":0,"exp":1'))],
        ['upper-case claim names', await sign(H, '{"JTI":"j","ISS":"kudurru","Sub":"s","PLAN":"trial","NODES":2,"IAT":0,"EXP":1}')],
        ['long s folds to s', await sign(H, '{"jti":"j","iss":"kudurru","\u017fub":"s","plan":"trial","nodes":2,"iat":0,"exp":1}')],
        ['unknown claims, null nbf and features', await sign(H, P('"aud":"x","nbf":null,"features":null,"nodes":1,"iat":0,"exp":1'))],
        ['features []', await sign(H, P('"features":[],"nodes":1,"iat":0,"exp":1'))],
        ['unknown features only', await sign(H, P('"features":["teleport"],"nodes":1,"iat":0,"exp":1'))],
        ['a lone surrogate escape', await sign(H, '{"jti":"j","iss":"kudurru","sub":"a\\ud800","plan":"trial","nodes":2,"iat":0,"exp":1}')],
        ['exp missing', await sign(H, P('"nodes":1,"iat":0'))],
        ['exp equal to iat', await sign(H, P('"nodes":1,"iat":5,"exp":5'))],
        ['iss Kudurru', await sign(H, '{"jti":"j","iss":"Kudurru","sub":"s","plan":"trial","nodes":1,"iat":0,"exp":1}')],
        ['blank sub (Go space set)', await sign(H, '{"jti":"j","iss":"kudurru","sub":" \\u0085\\u3000","plan":"trial","nodes":1,"iat":0,"exp":1}')],
        ['plan Personal', await sign(H, '{"jti":"j","iss":"kudurru","sub":"s","plan":"Personal","nodes":1,"iat":0,"exp":1}')],
        ['nodes 0', await sign(H, P('"nodes":0,"iat":0,"exp":1'))],
        ['nodes 2^31', await sign(H, P('"nodes":2147483648,"iat":0,"exp":1'))],
        ...(await Promise.all(
          ['-1', '0', '-0', '5', '1e3', '3.0', '"3"', 'null', 'true', '[]', '2147483648', '9223372036854775808'].map(
            async (n): Promise<[string, string]> => [`devices ${n}`, await sign(H, P(`"nodes":1,"devices":${n},"iat":0,"exp":1`))],
          ),
        )),
        ['DEVICES, upper case', await sign(H, P('"nodes":1,"DEVICES":-1,"iat":0,"exp":1'))],
        ['deviceſ, long s', await sign(H, P('"nodes":1,"device\u017f":-1,"iat":0,"exp":1'))],
        ['devices twice, last wins', await sign(H, P('"nodes":1,"devices":5,"devices":-1,"iat":0,"exp":1'))],
        ['int64 overflow', await sign(H, P('"nodes":1,"iat":0,"exp":9223372036854775808'))],
        ['duplicate key, last wins', await sign(H, P('"nodes":3,"nodes":0,"iat":0,"exp":1'))],
        ['trailing bytes', await sign(H, P('"nodes":1,"iat":0,"exp":1') + ' x')],
        ['null payload', await sign(H, 'null')],
        ['array payload', await sign(H, '[1]')],
        ['empty payload', await sign(H, '')],
      ];
      const go = await nodeStatus(cases.map(([, k]) => ({ key: k, now: 1 })));
      const goCode = (r: NodeStatus): string => {
        if (!r.setError) return 'ok';
        if (r.setError.startsWith('license key is not a valid signed token')) return 'malformed';
        if (r.setError.startsWith('license key is signed with a key this build does not trust')) return 'unknown_key';
        if (r.setError.startsWith('license key signature does not verify')) return 'bad_signature';
        return r.setError;
      };
      const keyring = new Map([[GOLDEN.kid, GOLDEN.publicKey]]);
      for (let i = 0; i < cases.length; i++) {
        const [name, token] = cases[i]!;
        let ts = 'ok';
        try {
          await verify(token, keyring);
        } catch (e) {
          ts = e instanceof VerifyError ? e.code : String(e);
        }
        expect({ name, code: ts }).toEqual({ name, code: goCode(go[i]!) });
      }
    },
    180_000,
  );

  test(
    'a key from a kid the node does not trust is invalid there',
    async () => {
      const key = await signer.sign(claimsFor('lic_ORACLEtest02', keys[0]!.terms, signedAt));
      const forged = key.replace(/^[^.]+/, Buffer.from('{"alg":"EdDSA","kid":"kudurru-2099-1","typ":"JWT"}').toString('base64url'));
      const [r] = await nodeStatus([{ key: forged, now: Math.floor(signedAt.getTime() / 1000) }]);
      expect(r!.state).toBe('invalid');
      expect(r!.setError).toBe('license key is signed with a key this build does not trust');
    },
    180_000,
  );
});
