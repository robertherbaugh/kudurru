// Devices that wait for approval: the count next to "Devices" in the navigation
// and the notice above the list. Both show nothing when no device waits or
// without devices.read.
import { Badge } from '@astryxdesign/core/Badge';
import { Banner } from '@astryxdesign/core/Banner';
import { Link } from '@astryxdesign/core/Link';
import { useDevices } from '../../api/devices';

/** How many are counted; more show as "100+". */
const COUNTED = 100;

/** "2", "100+", or undefined when none waits. */
function useWaiting(): string | undefined {
  const { data } = useDevices({ state: 'pending', limit: COUNTED }, { refetchInterval: 60_000 });
  if (!data?.items.length) return undefined;
  return `${data.items.length}${data.continue ? '+' : ''}`;
}

const waitingText = (n: string) => (n === '1' ? '1 device waits for approval' : `${n} devices wait for approval`);

export function WaitingDevicesBadge() {
  const n = useWaiting();
  return n ? <Badge data-testid="devices-badge" variant="warning" label={n} aria-label={waitingText(n)} /> : null;
}

export function WaitingDevicesNotice() {
  const n = useWaiting();
  if (!n) return null;
  return (
    <Banner
      data-testid="devices-waiting"
      status="info"
      title={waitingText(n)}
      description="Until somebody approves it, a waiting device gets no answers from this server."
      endContent={<Link href="/devices?state=pending">Show them</Link>}
      collapsible={false}
    />
  );
}
