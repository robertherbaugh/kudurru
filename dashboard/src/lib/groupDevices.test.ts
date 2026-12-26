import { describe, expect, it } from 'vitest';
import { GROUP_DEVICE_DEFAULTS, groupDevicesBody, groupDevicesDraft, groupDevicesError, internalDomainError, maxPauseError, portalBypassError, trustedNetworkErrors } from './groupDevices';

const PIN = 'sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI=';
const OFFICE = { name: 'Head office', url: 'https://intranet.corp.example', spki: PIN };

describe('ClientGroup.spec.devices', () => {
  it('fills in the defaults and never writes them', () => {
    expect(groupDevicesDraft(undefined)).toEqual(GROUP_DEVICE_DEFAULTS);
    expect(groupDevicesDraft({ failMode: 'closed', notice: '' })).toEqual({ ...GROUP_DEVICE_DEFAULTS, failMode: 'closed' });
    expect(groupDevicesBody(groupDevicesDraft(undefined))).toBeUndefined();
    expect(groupDevicesBody(groupDevicesDraft({ failMode: 'closed' }))).toEqual({ failMode: 'closed' });
    // Other spellings of the same duration are the default too.
    expect(groupDevicesBody({ ...GROUP_DEVICE_DEFAULTS, maxPause: '60m', portalBypass: '300s' })).toBeUndefined();
    expect(groupDevicesBody({ ...GROUP_DEVICE_DEFAULTS, maxPause: '0s', portalBypass: '0' })).toEqual({ maxPause: '0s', portalBypass: '0' });
  });

  it('cleans what somebody typed', () => {
    const body = groupDevicesBody({ ...GROUP_DEVICE_DEFAULTS, internalDomains: [' corp.example ', '', 'corp.example'], trustedNetworks: [{ name: ' Head office ', url: OFFICE.url, spki: ` ${PIN}` }], notice: '  ' });
    expect(body).toEqual({ internalDomains: ['corp.example'], trustedNetworks: [OFFICE] });
  });

  it('checks the bounds of the server', () => {
    expect(portalBypassError('30m')).toBeNull();
    expect(portalBypassError('31m')).toMatch(/30 minutes/);
    expect(maxPauseError('24h')).toBeNull();
    expect(maxPauseError('25h')).toMatch(/24 hours/);
    expect(maxPauseError('soon')).toMatch(/duration/);
    expect(internalDomainError('corp.example')).toBeNull();
    expect(internalDomainError('*.corp.example')).toBeTruthy();
    expect(trustedNetworkErrors(OFFICE)).toEqual({});
    expect(trustedNetworkErrors({ name: '', url: 'http://x', spki: 'sha256/short' })).toMatchObject({ name: expect.any(String), url: expect.any(String), spki: expect.any(String) });
    expect(trustedNetworkErrors(OFFICE, ['intranet.corp.example']).url).toMatch(/address of this server/);
  });

  it('names the first problem of a draft', () => {
    const d = (patch: object) => groupDevicesError({ ...GROUP_DEVICE_DEFAULTS, ...patch });
    expect(d({})).toBeNull();
    expect(d({ internalDomains: ['a b'] })).toBe('a b is not a domain');
    expect(d({ internalDomains: Array.from({ length: 101 }, (_, i) => `d${i}.example`) })).toBe('At most 100 internal domains');
    expect(d({ trustedNetworks: Array.from({ length: 21 }, () => OFFICE) })).toBe('At most 20 trusted networks');
    expect(d({ trustedNetworks: [{ ...OFFICE, spki: '' }] })).toBe('Complete the trusted networks');
    expect(d({ failMode: 'closed', portalBypass: '2h' })).toMatch(/^Sign-in pages/);
    // Without "Answer no names" the field is hidden, so it cannot hold a save up.
    expect(d({ portalBypass: '2h' })).toBeNull();
    expect(d({ maxPause: '3d' })).toMatch(/^Longest pause/);
    expect(d({ notice: 'x'.repeat(501) })).toMatch(/500/);
  });
});
