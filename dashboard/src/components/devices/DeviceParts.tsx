// Pieces that several device views share: the protection of a device as one
// dot and one word, and what the signed-in user may do.
import { HStack } from '@astryxdesign/core/Stack';
import { StatusDot } from '@astryxdesign/core/StatusDot';
import { Text } from '@astryxdesign/core/Text';
import { useCannotReason, usePrimaryOnly } from '../../api/context';
import type { DeviceInfo, DeviceSeats } from '../../api/types';
import { deviceHealth, seatsLock } from '../../lib/devices';
import { formatRelative } from '../../lib/format';

/** How a device is doing. The color never stands alone. */
export function DeviceHealthLabel({ device }: { device: Pick<DeviceInfo, 'state' | 'kind' | 'status'> }) {
  const h = deviceHealth(device);
  return (
    <HStack gap={2} vAlign="center">
      <StatusDot variant={h.tone} label={h.label} tooltip={h.text} />
      <Text>{h.label}</Text>
    </HStack>
  );
}

export function lastSeenText(device: Pick<DeviceInfo, 'status'>): string {
  return device.status ? formatRelative(device.status.lastSeen) : 'never';
}

export interface DeviceAccess {
  /** Why another device cannot be added (permission, follower, license); undefined: it can. */
  add: string | undefined;
  /** Why a link for an existing device cannot be made. It takes no license seat. */
  relink: string | undefined;
  deleteLink: string | undefined;
  profile: string | undefined;
  edit: string | undefined;
  batch: string | undefined;
  approve: string | undefined;
  revoke: string | undefined;
  removalCode: string | undefined;
}

/** Why each action is not available to this user, on this node, with this license. */
export function useDeviceAccess(seats?: DeviceSeats): DeviceAccess {
  const cannot = useCannotReason();
  const primaryOnly = usePrimaryOnly();
  const why = (verb: string, operation: string) => cannot('devices', verb) ?? primaryOnly(operation);
  const lock = seatsLock(seats)?.title;
  return {
    add: why('enroll', 'createDeviceToken') ?? lock,
    relink: why('enroll', 'createDeviceToken'),
    deleteLink: why('enroll', 'deleteDeviceToken'),
    profile: why('enroll', 'createDeviceProfile') ?? lock,
    edit: why('write', 'updateDevice'),
    batch: why('write', 'batchDevices'),
    approve: why('approve', 'approveDevice') ?? lock,
    revoke: why('delete', 'revokeDevice'),
    removalCode: cannot('devices', 'write'),
  };
}
