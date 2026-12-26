// One action on many devices: the requests, and one report of what did not work.
// Toasts would show a few failures for some seconds; an administrator with 500
// devices needs the count, the reasons and what is left to do.
import { Banner } from '@astryxdesign/core/Banner';
import { List, ListItem } from '@astryxdesign/core/List';
import { VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { qk, useApi } from '../../api/context';
import { DEVICE_BATCH_MAX } from '../../api/devices';
import type { DeviceBatch, DeviceInfo } from '../../api/types';
import { deviceTitle } from '../../lib/devices';
import { formatExact } from '../../lib/format';
import { errorText, useNotify } from '../Feedback';

/** How many devices a report names. */
const NAMED = 10;

export interface BatchRequest {
  action: DeviceBatch['action'];
  devices: DeviceInfo[];
  group?: string;
  /** How a success is told, such as "Approved". */
  done: string;
}

export interface BatchResult {
  total: number;
  ok: number;
  /** The devices that the server looked at and did not change. */
  failed: { name: string; error: string }[];
  /** Why the rest was not even tried. */
  stopped: string | undefined;
  /** Every device that is as it was, for another try. */
  left: DeviceInfo[];
}

/** Runs the action in requests that the server accepts. A request that fails as a whole ends the
 * run: what the requests before it did stays, and the result says so. */
export function useDeviceBatch() {
  const api = useApi();
  const qc = useQueryClient();
  const notify = useNotify();
  return useMutation({
    mutationFn: async ({ action, devices, group }: BatchRequest): Promise<BatchResult> => {
      const left = new Map(devices.map((d) => [d.id, d]));
      const failed: BatchResult['failed'] = [];
      let stopped: string | undefined;
      for (let i = 0; i < devices.length && stopped === undefined; i += DEVICE_BATCH_MAX) {
        const items = devices.slice(i, i + DEVICE_BATCH_MAX).map(({ id, uid }) => ({ id, uid }));
        try {
          const { processed } = await api.devices.batch({ action, ...(group ? { group } : {}), items });
          for (const s of processed.success) left.delete(s.item);
          for (const f of processed.errors) {
            const d = left.get(f.item);
            failed.push({ name: d ? deviceTitle(d) : f.item, error: f.error });
          }
        } catch (err) {
          stopped = errorText(err);
        }
      }
      return { total: devices.length, ok: devices.length - left.size, failed, stopped, left: [...left.values()] };
    },
    onSuccess: ({ ok }, v) => {
      if (ok) notify.success(`${v.done} ${formatExact(ok)} device${ok === 1 ? '' : 's'}`);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.devices() }),
  });
}

/** What a batch could not do; nothing after a complete success. */
export function BatchReport({ result, onDismiss }: { result: BatchResult | undefined; onDismiss?: () => void }) {
  if (!result?.left.length) return null;
  const { ok, total, failed, stopped, left } = result;
  const title =
    ok === 0 ? 'No device was changed' : stopped ? `Only ${formatExact(ok)} of ${formatExact(total)} devices were changed` : `${formatExact(left.length)} of ${formatExact(total)} devices were not changed`;
  return (
    <VStack data-testid="batch-report">
      <Banner status="error" title={title} description={stopped} collapsible={false} {...(onDismiss ? { isDismissable: true, onDismiss } : {})}>
        {failed.length ? (
          <List density="compact" listStyle="disc">
            {failed.slice(0, NAMED).map((f, i) => (
              <ListItem key={i} label={<Text>{`${f.name}: ${f.error}`}</Text>} />
            ))}
            {failed.length > NAMED ? <ListItem label={`and ${formatExact(failed.length - NAMED)} more`} /> : null}
          </List>
        ) : null}
      </Banner>
    </VStack>
  );
}
