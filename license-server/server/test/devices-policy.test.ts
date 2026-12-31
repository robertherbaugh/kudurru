// The device rules of a key (dev-docs/device-agent.md 10.1), without a
// database: what the policy shared by issue, renewal, change and request
// approval refuses, the claims it leads to, and how the portal words the
// devices of a key. A personal key takes no device number on any path: it
// covers PERSONAL_DEVICES on the node, and the portal says nothing about
// it in the key. The final signer is tested in jws.test.ts, the agreement
// with the node in node-oracle.test.ts, the paths in devices.test.ts.
import { describe, expect, test } from 'bun:test';
import { deviceLimitOf, devicesInWords, MAX_DEVICES, PERSONAL_DEVICES, PLANS, POLICY } from '../../shared/catalog';
import { expFor } from '../../shared/dates';
import { HttpError } from '../http/errors';
import { assertPolicy, claimsFor, noDevicesField, personalRenewal, policyIssues, type KeyTerms } from '../licensing/claims';
import { encodeClaims } from '../licensing/jws';
import { validate, v } from '../http/body';

const now = new Date('2026-10-12T09:30:00Z');
const base: KeyTerms = { licensee: 'Organization', plan: 'enterprise', nodes: 1, devices: null, features: null, expiresOn: '2026-11-12' };
const PAID = ['business', 'enterprise', 'trial'] as const;

describe('device terms policy', () => {
  test.each(PLANS.map((p) => p.key))('%s without a number is signable and says nothing about devices', (plan) => {
    const terms = { ...base, plan };
    expect(policyIssues(terms, now)).toEqual([]);
    const claims = claimsFor('lic_policy', terms, now);
    expect(Object.keys(claims)).not.toContain('devices');
    expect(encodeClaims(claims)).not.toContain('devices');
  });

  test.each([1, 5, 99, 100, 101, 250, MAX_DEVICES, 0, -1, 1.5])('a personal key never takes the number %p', (devices) => {
    for (const features of [null, ['devices'], ['oidc', 'devices']]) {
      const issues = policyIssues({ ...base, plan: 'personal', devices, features }, now);
      expect(issues.filter((i) => i.field === 'devices')).toEqual([{ field: 'devices', message: 'A personal key always covers 100 managed devices and carries no device number.' }]);
    }
  });

  test('the refusal is a 400 that names the field', () => {
    let caught: unknown;
    try {
      assertPolicy({ ...base, plan: 'personal', devices: 250 }, now, (field) => `terms.${field}`);
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(HttpError);
    expect(caught).toMatchObject({ status: 400, key: 'invalid', fields: ['terms.devices'] });
  });

  test('a personal key with a number (it can only be a row written by hand) has no self-service renewal', () => {
    const terms = { ...base, plan: 'personal' as const, expiresOn: '2026-10-20' };
    expect(personalRenewal(terms, expFor(terms.expiresOn), now)).toBe('2027-10-20');
    expect(personalRenewal({ ...terms, devices: 250 }, expFor(terms.expiresOn), now)).toBeNull();
  });

  test.each(PAID)('%s: 1 to MAX_DEVICES, in the claims as typed', (plan) => {
    for (const devices of [1, 40, MAX_DEVICES]) {
      for (const features of [null, ['devices'], ['devices', 'oidc']]) {
        const terms = { ...base, plan, devices, features };
        expect(policyIssues(terms, now)).toEqual([]);
        expect(claimsFor('lic_policy', terms, now).devices).toBe(devices);
      }
    }
    for (const devices of [0, -1, 1.5, MAX_DEVICES + 1, Number.NaN]) {
      expect(policyIssues({ ...base, plan, devices }, now)).toEqual([{ field: 'devices', message: 'The device number must be a whole number from 1 to 100000, or empty.' }]);
    }
  });

  test.each(PAID)('%s: a number and the feature go together', (plan) => {
    expect(policyIssues({ ...base, plan, features: ['oidc', 'devices'] }, now)).toEqual([{ field: 'devices', message: 'Managed devices need a device number.' }]);
    expect(policyIssues({ ...base, plan, devices: 40, features: ['oidc'] }, now)).toEqual([{ field: 'features', message: 'A key with a device number must include Managed devices.' }]);
  });

  test('a body that cannot set a number refuses one instead of dropping it', () => {
    const Shape = v.object({ devices: noDevicesField });
    expect(validate(Shape, {})).toEqual({});
    expect(validate(Shape, { devices: null })).toEqual({ devices: null });
    for (const devices of [0, 1, 100, 250, '250']) expect(() => validate(Shape, { devices })).toThrow(HttpError);
  });
});

describe('devices in words', () => {
  test.each([
    [{ plan: 'personal', devices: null, features: null }, 100, 'Up to 100 (included)'],
    // Only a key signed by hand: the node ignores the list and a smaller number.
    [{ plan: 'personal', devices: null, features: ['oidc'] }, 100, 'Up to 100 (included)'],
    [{ plan: 'personal', devices: 5, features: ['oidc'] }, 100, 'Up to 100 (included)'],
    [{ plan: 'business', devices: null, features: null }, 0, 'None'],
    [{ plan: 'enterprise', devices: null, features: ['devices'] }, 0, 'None'],
    [{ plan: 'trial', devices: 10, features: null }, 10, 'Up to 10'],
    [{ plan: 'enterprise', devices: 2500, features: ['devices'] }, 2500, 'Up to 2,500'],
    [{ plan: 'business', devices: 40, features: ['oidc'] }, 0, 'None (Managed devices is not among the features)'],
  ] as const)('%p', (terms, limit, words) => {
    expect(deviceLimitOf(terms)).toBe(limit);
    expect(devicesInWords(terms)).toBe(words);
  });

  test('the policy object names both numbers, and the personal plan its devices', () => {
    expect(POLICY).toMatchObject({ personalDevices: PERSONAL_DEVICES, maxDevices: MAX_DEVICES });
    expect(PLANS.find((p) => p.key === 'personal')!.description).toContain(`${PERSONAL_DEVICES} managed devices`);
  });
});
