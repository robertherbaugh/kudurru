// What disabling an account does not do: the devices of the person have their
// own keys and keep working. Shown where an account is disabled.
import { Banner } from '@astryxdesign/core/Banner';
import { Link } from '@astryxdesign/core/Link';
import { DEVICE_PAGE_MAX, useDevices } from '../../api/devices';

export function OwnerDevicesNote({ owner }: { owner: string }) {
  // The search also finds the name inside other names.
  const { data } = useDevices({ q: owner, limit: DEVICE_PAGE_MAX }, { enabled: owner !== '', refetchInterval: false });
  const n = data?.items.filter((d) => d.owner === owner).length ?? 0;
  if (n === 0) return null;
  const count = `${n}${data?.continue ? ' or more' : ''}`;
  return (
    <Banner
      data-testid="owner-devices"
      status="warning"
      title={count === '1' ? '1 device of this account keeps working' : `${count} devices of this account keep working`}
      description="Each device has its own key. To stop one, revoke it on the Devices page."
      endContent={<Link href={`/devices?q=${encodeURIComponent(owner)}`}>Show them</Link>}
      collapsible={false}
    />
  );
}
