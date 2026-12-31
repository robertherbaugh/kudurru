import { describe, expect, it } from 'vitest';
import type { DeviceEndpointSetting, DeviceInfo, DeviceSetup, DeviceStatus, DeviceTokenInfo } from '../api/types';
import {
  addressDraft,
  addressError,
  addressText,
  addressURL,
  clientLabel,
  deviceHealth,
  deviceNameError,
  endpointReasonText,
  enrolledViaText,
  clientAddress,
  hasOwnAddresses,
  installersSigned,
  isBareAddress,
  isDeviceName,
  listenerPort,
  mergeEndpoints,
  newEndpoints,
  profileEndpoints,
  reachedFromOutside,
  readmittingTokens,
  reasonText,
  seatsLabel,
  seatsLock,
  strictText,
  tamperText,
  tokenEnded,
  tokenUsable,
  usesText,
} from './devices';

const HOME: DeviceEndpointSetting = { id: 'home', dns: 'https://192.0.2.10:8443/dns-query', scope: 'lan' };
const AWAY: DeviceEndpointSetting = { id: 'away', dns: 'https://dns.home.example/dns-query', scope: 'public' };

const status = (s: Partial<DeviceStatus>): DeviceStatus => ({
  lastSeen: new Date().toISOString(), address: '192.0.2.57', transport: 'doh', node: 'n', agentVersion: '0.3.0', osVersion: '', protection: '', reason: '', strict: 'off', endpoint: '', endpoints: [], gaps: [], tamper: [], ...s,
});

const LISTENER: DeviceSetup['listener'] = { state: 'listening', address: '0.0.0.0:8443', error: '', http3: false };

const token = (t: Partial<DeviceTokenInfo>): DeviceTokenInfo => ({
  id: 't1', description: '', group: 'default/default', owner: '', createdBy: 'admin', maxUses: 1, uses: 0, expiresAt: '2030-01-01T00:00:00Z', requireApproval: false, replaceSameMachine: true, device: '', ...t,
});

describe('names', () => {
  it('knows a device row by its prefix and shows the name only', () => {
    expect(isDeviceName('device:danas-laptop')).toBe(true);
    expect(clientLabel('device:danas-laptop')).toBe('danas-laptop');
    for (const other of ['device:', '192.0.2.1', 'devices-laptop', undefined]) expect(isDeviceName(other)).toBe(false);
    expect(clientLabel('192.0.2.1')).toBe('192.0.2.1');
  });

  it('shows no address where the log keeps none', () => {
    expect(clientAddress({ ip: '0.0.0.0', name: 'device:danas-laptop' })).toBe('');
    expect(clientAddress({ ip: '192.0.2.57', name: 'device:danas-laptop' })).toBe('192.0.2.57');
    expect(clientAddress({ ip: '0.0.0.0', name: 'tablet' })).toBe('0.0.0.0');
  });

  it('checks a name as the server does', () => {
    for (const ok of ['a', 'danas-laptop', 'x'.repeat(40), '3com']) expect(deviceNameError(ok)).toBeNull();
    for (const bad of ['', 'Dana', '-a', 'a-', 'x'.repeat(41), 'a_b', 'a b']) expect(deviceNameError(bad)).toMatch(/small letters/);
  });
});

describe('what a device reports', () => {
  it('names every state in one word, the record before the report', () => {
    const d = (over: Partial<DeviceInfo>) => deviceHealth({ state: 'active', kind: 'agent', status: status({ protection: 'protected' }), ...over });
    expect(d({})).toMatchObject({ tone: 'success', label: 'Protected' });
    expect(d({ state: 'pending' }).label).toBe('Waiting for approval');
    expect(d({ state: 'disabled' }).label).toBe('Disabled');
    expect(d({ status: null }).label).toBe('Not seen yet');
    expect(d({ status: status({ protection: 'unprotected' }) })).toMatchObject({ tone: 'warning', label: 'Not protected' });
    expect(d({ status: status({ protection: 'blocked' }) })).toMatchObject({ tone: 'error', label: 'No DNS' });
    expect(d({ status: status({ protection: 'portal' }) }).label).toBe('Signing in');
    expect(d({ status: status({ protection: 'paused' }) }).label).toBe('Paused');
    expect(d({ status: status({ protection: 'trusted_network' }) })).toMatchObject({ tone: 'success', label: 'Trusted network' });
    // A profile never reports, whatever its status says.
    expect(d({ kind: 'profile', status: status({}) }).label).toBe('Seen');
    expect(d({ status: status({}) }).label).toBe('No report');
    expect(d({ status: status({ protection: 'something_new' }) }).label).toBe('something_new');
  });

  it('takes a good report back after a day of silence, and keeps a bad one', () => {
    const now = Date.now();
    const seen = (hours: number, protection: string) => deviceHealth({ state: 'active', kind: 'agent', status: status({ protection, lastSeen: new Date(now - hours * 3_600_000).toISOString() }) }, now);
    expect(seen(23, 'protected').label).toBe('Protected');
    expect(seen(25, 'protected')).toMatchObject({ tone: 'neutral', label: 'Silent', text: expect.stringContaining('It last said that it was protected') });
    expect(seen(25, 'trusted_network')).toMatchObject({ tone: 'neutral', label: 'Silent', text: expect.stringContaining('was in a trusted network') });
    expect(seen(25, 'blocked')).toMatchObject({ tone: 'error', label: 'No DNS' });
  });

  it('has a sentence for every code of the report schema, and shows an unknown one as it is', () => {
    // dev-docs/device-agent.md 5.11: keep in step with the protocol package.
    for (const code of [
      'server_unreachable', 'lan_only', 'server_draining', 'server_unavailable', 'device_unknown', 'device_disabled', 'device_expired', 'pin_mismatch', 'bad_certificate', 'clock_wrong', 'wrong_server', 'no_network',
      'no_network_dns', 'captive_portal', 'paused_by_user', 'trusted_network', 'dns_bypassed', 'port53_busy', 'loopback_blocked', 'config_unsupported', 'credential_ignored', 'not_running',
    ]) expect(reasonText(code)).toMatch(/^[A-Z].*\.$/);
    for (const code of ['resolve_failed', 'timeout', 'refused', 'pin_mismatch', 'bad_certificate', 'wrong_server', 'denied', 'unavailable', 'credential_ignored', 'http_error']) expect(endpointReasonText(code)).toMatch(/^[A-Z]/);
    for (const code of ['dns_settings_changed', 'service_stopped', 'agent_killed', 'clock_set_back', 'state_restored', 'uninstall_refused']) expect(tamperText(code)).toMatch(/^(The|An|Somebody) /);
    expect(reasonText('from_a_newer_agent')).toBe('from_a_newer_agent');
    expect(endpointReasonText('x')).toBe('x');
    expect(tamperText('x')).toBe('x');
    expect([strictText('off'), strictText('active'), strictText('failed'), strictText('')]).toEqual(['Off', 'On', 'Could not be turned on', '–']);
  });

  it('takes the newest success at a public address as "reached from outside"', () => {
    const at = (id: string, ok: boolean, checkedAt: string) => ({ id, ok, reason: '', checkedAt });
    const d = { status: status({ endpoints: [at('home', true, '2026-01-03T00:00:00Z'), at('away', true, '2026-01-01T00:00:00Z')] }) };
    expect(reachedFromOutside(d, [HOME, AWAY])).toBe('2026-01-01T00:00:00Z');
    expect(reachedFromOutside(d, [HOME])).toBeUndefined();
    expect(reachedFromOutside({ status: status({ endpoints: [at('away', false, '2026-01-01T00:00:00Z')] }) }, [HOME, AWAY])).toBeUndefined();
    expect(reachedFromOutside({ status: null }, [HOME, AWAY])).toBeUndefined();
  });

  it('says how a device was added', () => {
    expect(enrolledViaText({ enrolledVia: 'token:abc', approvedBy: '' })).toBe('Link abc');
    expect(enrolledViaText({ enrolledVia: 'browser', approvedBy: 'admin' })).toBe('Confirmed in the browser, approved by admin');
    expect(enrolledViaText({ enrolledVia: 'file', approvedBy: '' })).toBe('A file on the server');
  });
});

describe('links', () => {
  const now = Date.parse('2026-06-01T00:00:00Z');
  it('end by use or by time', () => {
    expect(tokenUsable(token({}), now)).toBe(true);
    expect(tokenEnded(token({ uses: 1 }), now)).toBe('Used');
    expect(tokenEnded(token({ expiresAt: '2026-05-31T00:00:00Z' }), now)).toBe('Expired');
    expect(tokenUsable(token({ maxUses: 0, uses: 500, expiresAt: null }), now)).toBe(true);
    expect(usesText(token({ maxUses: 25, uses: 3 }))).toBe('3 of 25');
    expect(usesText(token({ maxUses: 0, uses: 3 }))).toBe('3, no limit');
  });

  it('that would let a revoked machine in again are found', () => {
    const gone = [{ id: 'd1', enrolledVia: 'token:many' }];
    const many = token({ id: 'many', maxUses: 25, uses: 5 });
    const own = token({ id: 'own', device: 'd1' });
    const used = token({ id: 'many2', uses: 1 });
    expect(readmittingTokens(gone, [many, own, used, token({ id: 'other' })], now)).toEqual([many, own]);
    expect(readmittingTokens(gone, [{ ...many, uses: 25 }], now)).toEqual([]);
    expect(readmittingTokens([{ id: 'd1', enrolledVia: 'browser' }], [many], now)).toEqual([]);
  });
});

describe('seats', () => {
  it('explains each reason, and an unknown one as not included', () => {
    const s = (reason: string, limit = 0) => seatsLock({ allowed: false, inUse: 3, limit, reason });
    expect(seatsLock(undefined)).toBeNull();
    expect(s('')).toBeNull();
    expect(s('no_license')?.title).toBe('Adding devices needs a license key');
    expect(s('expired')?.title).toBe('The license key has expired');
    expect(s('invalid')?.title).toBe('The license key is invalid');
    expect(s('not_included')?.title).toBe('This license does not include devices');
    expect(s('a_new_reason')?.title).toBe('This license does not include devices');
    expect(s('limit_reached', 1000)?.title).toBe('All 1,000 licensed devices are in use');
    expect(seatsLabel({ allowed: true, inUse: 3, limit: 100, reason: '' })).toBe('3 of 100 devices');
    expect(seatsLabel({ allowed: false, inUse: 1, limit: 0, reason: 'expired' })).toBe('1 device');
  });
});

describe('addresses', () => {
  it('turns what people type into the address of the setting', () => {
    expect(addressURL('192.0.2.10', 'lan')).toBe('https://192.0.2.10:8443/dns-query');
    expect(addressURL(' dns.home.example ', 'public')).toBe('https://dns.home.example/dns-query');
    expect(addressURL('dns.home.example:8443', 'public')).toBe('https://dns.home.example:8443/dns-query');
    expect(addressURL('dns.home.example:443', 'lan')).toBe('https://dns.home.example/dns-query');
    expect(addressURL('https://dns.home.example', 'lan')).toBe('https://dns.home.example/dns-query');
    expect(addressURL('https://dns.home.example/other', 'public')).toBe('https://dns.home.example/other');
    expect(addressURL('2001:db8::10', 'lan')).toBe('https://[2001:db8::10]:8443/dns-query');
    expect(addressURL('[2001:db8::10]:444', 'lan')).toBe('https://[2001:db8::10]:444/dns-query');
    expect(addressURL('', 'lan')).toBeUndefined();
    expect(addressURL('two words', 'lan')).toBeUndefined();
  });

  it('refuses what no laptop could use, in words', () => {
    expect(addressError('', 'lan')).toBeNull();
    expect(addressError('dns.home.example', 'lan')).toBeNull();
    expect(addressError('http://dns.home.example', 'lan')).toBe('Devices only use https');
    for (const own of ['localhost', 'https://localhost:8080', '127.0.0.1', '[::1]', '0.0.0.0', 'x.localhost']) expect(addressError(own, 'lan')).toMatch(/the laptop itself/);
    for (const bad of ['two words', 'ftp://x', 'https://', 'user:pw@host', 'host?x=1', '192.0.2', 'häuschen_%']) expect(addressError(bad, 'lan')).toBeTruthy();
  });

  it('shows a saved address the short way, and types back to the same', () => {
    for (const [dns, scope, text] of [
      [HOME.dns, 'lan', '192.0.2.10'],
      [AWAY.dns, 'public', 'dns.home.example'],
      ['https://dns.home.example:8443/dns-query', 'public', 'dns.home.example:8443'],
      ['https://dns.home.example/dns-query', 'lan', 'dns.home.example:443'],
      ['https://[2001:db8::10]:8443/dns-query', 'lan', '2001:db8::10'],
      ['https://dns.home.example/other', 'public', 'https://dns.home.example/other'],
    ] as const) {
      expect(addressText(dns, scope)).toBe(text);
      expect(addressURL(text, scope)).toBe(dns);
    }
    expect(addressText('not a url', 'lan')).toBe('not a url');
  });

  it('knows a bare address from a name', () => {
    for (const a of ['203.0.113.5', '203.0.113.5:8443', '2001:db8::1', 'https://203.0.113.5']) expect(isBareAddress(a)).toBe(true);
    for (const n of ['dns.home.example', '', '5.example']) expect(isBareAddress(n)).toBe(false);
  });

  it('starts with the saved addresses, else with the best suggestion', () => {
    const candidates = [{ dns: 'https://192.0.2.10:8443/dns-query', source: 'browser' as const }, { dns: 'https://nas.example:8443/dns-query', source: 'browser' as const }];
    expect(addressDraft({ endpoints: [], candidates, listener: LISTENER })).toEqual({ home: '192.0.2.10', away: '' });
    expect(addressDraft({ endpoints: [], candidates: [], listener: LISTENER })).toEqual({ home: '', away: '' });
    expect(addressDraft({ endpoints: [HOME, AWAY], candidates, listener: LISTENER })).toEqual({ home: '192.0.2.10', away: 'dns.home.example' });
    expect(addressDraft({ endpoints: [AWAY], candidates, listener: LISTENER })).toEqual({ home: '', away: 'dns.home.example' });
  });

  it('adds a changed address beside the old one, home first and outside last', () => {
    expect(newEndpoints([], { home: '192.0.2.10', away: '' })).toEqual([HOME]);
    expect(newEndpoints([HOME], { home: '192.0.2.10', away: 'dns.home.example' })).toEqual([AWAY]);
    expect(newEndpoints([HOME, AWAY], { home: '192.0.2.10', away: 'dns.home.example' })).toEqual([]);
    const added = newEndpoints([HOME, AWAY], { home: '192.0.2.11', away: 'other.example' });
    expect(added.map((e) => e.id)).toEqual(['home-2', 'away-2']);
    expect(mergeEndpoints([HOME, AWAY], added).map((e) => e.id)).toEqual(['home-2', 'home', 'away-2', 'away']);
    // The next time the dialog opens, it shows the address that was typed last.
    expect(addressDraft({ endpoints: mergeEndpoints([HOME, AWAY], added), candidates: [], listener: LISTENER })).toEqual({ home: '192.0.2.11', away: 'other.example' });
    expect(mergeEndpoints([HOME], added.slice(1)).map((e) => e.id)).toEqual(['home', 'away-2']);
  });

  it('takes the port at home from the listener', () => {
    const other = { ...LISTENER, address: '[::]:9443' };
    expect(listenerPort({ listener: LISTENER, candidates: [] })).toBe('8443');
    expect(listenerPort({ listener: other, candidates: [] })).toBe('9443');
    // Before devices are on there is no listener, but the suggestions know its port.
    expect(listenerPort({ listener: { ...LISTENER, state: 'off', address: '' }, candidates: [{ dns: 'https://192.0.2.10:9443/dns-query', source: 'browser' }] })).toBe('9443');
    expect(listenerPort({ listener: { ...LISTENER, state: 'off', address: '' }, candidates: [] })).toBe('8443');
    expect(addressURL('dns.office.example', 'lan', '9443')).toBe('https://dns.office.example:9443/dns-query');
    expect(addressURL('dns.office.example:8443', 'lan', '9443')).toBe('https://dns.office.example:8443/dns-query');
    // What the field shows always reads back as the same address.
    const old = { endpoints: [HOME], candidates: [], listener: other };
    expect(addressDraft(old).home).toBe('192.0.2.10:8443');
    expect(newEndpoints(old.endpoints, addressDraft(old), listenerPort(old))).toEqual([]);
  });

  it('knows which addresses a native profile can use', () => {
    const api: DeviceEndpointSetting = { ...AWAY, id: 'edge', api: 'https://agent.home.example', trust: 'auto' };
    expect(profileEndpoints([HOME, AWAY, api, { ...AWAY, id: 'web', trust: 'webpki' }, { ...api, id: 'same', api: 'https://dns.home.example/' }, { ...api, id: 'pin', trust: 'pin' }]).map((e) => e.id)).toEqual(['edge', 'web']);
  });

  it('writes no empty field into the settings, and leaves special ones to Settings', () => {
    expect(mergeEndpoints([{ ...HOME, api: '', addresses: [], trust: 'auto' }], [])).toEqual([HOME]);
    const own: DeviceEndpointSetting = { ...AWAY, api: 'https://api.example/', addresses: ['203.0.113.5'], trust: 'webpki' };
    expect(mergeEndpoints([own], [])).toEqual([own]);
    expect(hasOwnAddresses({ endpoints: [HOME, AWAY] })).toBe(false);
    expect(hasOwnAddresses({ endpoints: [HOME, own] })).toBe(true);
  });
});

describe('installersSigned', () => {
  it('follows the name of the installer that the server gives', () => {
    expect(installersSigned({ msi: 'msiexec /i kudurru-agent_0.3.0_windows_x64_unsigned.msi /qn ENROLL_LINK="kdl1_x"' })).toBe(false);
    expect(installersSigned({ msi: 'msiexec /i kudurru-agent_0.3.0_windows_x64.msi /qn ENROLL_LINK="kdl1_x"' })).toBe(true);
  });
});
