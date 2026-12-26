// Managed devices (dev-docs/device-agent.md 8.1 and 8.2): the routes and the
// hooks the pages share. Reads never answer 402, so a locked page can still
// list what is enrolled.
import { useQuery, type Query } from '@tanstack/react-query';
import type { ApiClient } from './client';
import { qk, useApi, useCan } from './context';
import { isDeviceName } from '../lib/devices';
import type {
  DeviceActivation,
  DeviceApproval,
  DeviceBatch,
  DeviceCheckResult,
  DeviceEndpointSetting,
  DeviceInfo,
  DeviceList,
  DeviceProfile,
  DeviceProfileRequest,
  DeviceQuery,
  DeviceSetup,
  DeviceTokenCreated,
  DeviceTokenInfo,
  DeviceTokenRequest,
  DeviceUpdate,
  ListEnvelope,
  Processed,
} from './types';

const enc = encodeURIComponent;

/** The largest page of GET /devices (internal/api/devices.go MaxDevicePage). */
export const DEVICE_PAGE_MAX = 1000;
/** The most items of one POST /devices/batch (MaxDeviceBatch). */
export const DEVICE_BATCH_MAX = 500;

export function deviceEndpoints(c: ApiClient) {
  return {
    list: (q: DeviceQuery = {}) => c.get<DeviceList>('/devices', { ...q }),
    get: (id: string) => c.get<DeviceInfo>(`/devices/${enc(id)}`),
    /** Bound to the UID and the resourceVersion that were read (409 otherwise). */
    update: (id: string, body: DeviceUpdate) => c.patch<DeviceInfo>(`/devices/${enc(id)}`, body, 'application/json'),
    revoke: (id: string) => c.delete(`/devices/${enc(id)}`),
    approve: (id: string, body: DeviceApproval) => c.post<DeviceInfo>(`/devices/${enc(id)}/approve`, body),
    /** Each read is audited: call it on a click only. */
    removalCode: (id: string) => c.get<{ code: string }>(`/devices/${enc(id)}/removal-code`),
    batch: (body: DeviceBatch) => c.post<Processed>('/devices/batch', body),

    tokens: () => c.get<ListEnvelope<DeviceTokenInfo>>('/devices/tokens'),
    /** The answer holds the secret link once: call it directly, never through a query cache. */
    createToken: (body: DeviceTokenRequest) => c.post<DeviceTokenCreated>('/devices/tokens', body),
    deleteToken: (id: string) => c.delete(`/devices/tokens/${enc(id)}`),
    /** The answer holds the credential of the new device once. */
    createProfile: (body: DeviceProfileRequest) => c.post<DeviceProfile>('/devices/profiles', body),

    setup: () => c.get<DeviceSetup>('/devices/setup'),
    /** This node tries the addresses itself; without a body it tries the saved ones. */
    check: (endpoints?: DeviceEndpointSetting[]) => c.post<{ results: DeviceCheckResult[] }>('/devices/setup/check', endpoints ? { endpoints } : {}),

    own: () => c.get<ListEnvelope<DeviceInfo>>('/devices/own'),
    removeOwn: (id: string) => c.delete(`/devices/own/${enc(id)}`),
    lookupActivation: (code: string) => c.post<DeviceActivation>('/devices/activation/lookup', { code }),
    activate: (code: string) => c.post<DeviceInfo>('/devices/activation', { code }),
  };
}

/** How often a visible list or detail is read again. */
const DEVICE_POLL_MS = 30_000;

/** GET /devices; `enabled` narrows the permission check the hook makes itself. */
export function useDevices(q: DeviceQuery = {}, opts: { enabled?: boolean; refetchInterval?: number | false } = {}) {
  const api = useApi();
  const can = useCan();
  return useQuery({
    queryKey: qk.devices('list', q),
    queryFn: () => api.devices.list(q),
    enabled: can('devices', 'read') && opts.enabled !== false,
    refetchInterval: opts.refetchInterval ?? DEVICE_POLL_MS,
  });
}

export function useDevice(id: string) {
  const api = useApi();
  const can = useCan();
  return useQuery({
    queryKey: qk.devices('get', id),
    queryFn: () => api.devices.get(id),
    enabled: can('devices', 'read') && id !== '',
    refetchInterval: (query) => (query.state.error ? false : DEVICE_POLL_MS),
    retry: false,
  });
}

export function useDeviceTokens(enabled = true) {
  const api = useApi();
  const can = useCan();
  return useQuery({ queryKey: qk.devices('tokens'), queryFn: () => api.devices.tokens(), enabled: can('devices', 'read') && enabled, refetchInterval: DEVICE_POLL_MS });
}

export function useDeviceSetup(opts: { enabled?: boolean; refetchInterval?: number | false | ((q: Query<DeviceSetup>) => number | false) } = {}) {
  const api = useApi();
  const can = useCan();
  return useQuery({
    queryKey: qk.devices('setup'),
    queryFn: () => api.devices.setup(),
    enabled: can('devices', 'read') && opts.enabled !== false,
    refetchInterval: opts.refetchInterval ?? 60_000,
  });
}

/**
 * The device behind a `device:<name>` row of the query log or the client list,
 * for the link to its page. Undefined for every other client, without
 * devices.read, and for a device that was revoked (its rows keep the name).
 */
export function useDeviceByName(client: string | undefined): DeviceInfo | undefined {
  const name = client && isDeviceName(client) ? client.slice('device:'.length) : '';
  const list = useDevices({ q: name, limit: 100 }, { enabled: name !== '', refetchInterval: false });
  return name ? list.data?.items.find((d) => d.name === name) : undefined;
}

/** The IDs of the devices on a page of `device:<name>` rows, by name. */
export function useDeviceIDs(clients: string[]): ReadonlyMap<string, DeviceInfo> {
  const wanted = clients.some(isDeviceName);
  const list = useDevices({ limit: DEVICE_PAGE_MAX }, { enabled: wanted, refetchInterval: false });
  return new Map((wanted ? (list.data?.items ?? []) : []).map((d) => [`device:${d.name}`, d]));
}
