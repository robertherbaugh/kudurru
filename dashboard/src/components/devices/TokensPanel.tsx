// The enrollment links (GET /devices/tokens). A link's secret is shown once,
// where it is made; here are its limits and how to end it.
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Link } from '@astryxdesign/core/Link';
import { VStack } from '@astryxdesign/core/Stack';
import { pixel, proportional, Table, type TableColumn } from '@astryxdesign/core/Table';
import { Text } from '@astryxdesign/core/Text';
import { VisuallyHidden } from '@astryxdesign/core/VisuallyHidden';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { qk, useApi } from '../../api/context';
import { DEVICE_PAGE_MAX, useDevices, useDeviceSetup, useDeviceTokens } from '../../api/devices';
import type { DeviceInfo, DeviceSeats, DeviceTokenInfo } from '../../api/types';
import { deviceHref, deviceTitle, tokenEnded, tokenTitle, usesText } from '../../lib/devices';
import { formatDateTime, formatRelative } from '../../lib/format';
import { shortRef } from '../../lib/policies';
import { CopyText } from '../CopyText';
import { ErrorBanner, Loading, useNotify } from '../Feedback';
import { FormDialog } from '../FormDialog';
import { Panel } from '../layout/Page';
import { useDeviceAccess } from './DeviceParts';

type Row = DeviceTokenInfo & Record<string, unknown>;

export function TokensPanel({ seats, onNew }: { seats: DeviceSeats | undefined; onNew: () => void }) {
  const api = useApi();
  const qc = useQueryClient();
  const notify = useNotify();
  const access = useDeviceAccess(seats);
  const q = useDeviceTokens();
  // Only while devices.enrollment.browser is on.
  const signInLink = useDeviceSetup().data?.bundle;
  // The names behind the links that were made to reconnect a device.
  const known = useDevices({ limit: DEVICE_PAGE_MAX }, { enabled: !!q.data?.items.some((t) => t.device), refetchInterval: false }).data?.items;
  const [deleting, setDeleting] = useState<DeviceTokenInfo | null>(null);
  const remove = useMutation({
    mutationFn: (t: DeviceTokenInfo) => api.devices.deleteToken(t.id),
    onSuccess: (_r, t) => {
      notify.success(`Deleted ${tokenTitle(t)}`);
      setDeleting(null);
      void qc.invalidateQueries({ queryKey: qk.devices('tokens') });
    },
    onError: (err) => notify.error(err, 'The link was not deleted'),
  });

  const columns: TableColumn<Row>[] = [
    {
      key: 'description',
      header: 'Link',
      width: proportional(2, { minWidth: 160 }),
      renderCell: (t) => (
        <VStack gap={0.5}>
          <Text weight="semibold">{tokenTitle(t)}</Text>
          <Text type="supporting">
            {t.description ? `${t.id} · ` : ''}by {t.createdBy}
          </Text>
        </VStack>
      ),
    },
    {
      key: 'state',
      header: 'State',
      width: proportional(1, { minWidth: 90 }),
      renderCell: (t) => {
        const ended = tokenEnded(t);
        return <Badge variant={ended ? 'neutral' : 'success'} label={ended ?? 'Works'} />;
      },
    },
    { key: 'uses', header: 'Used', width: proportional(1, { minWidth: 90 }), renderCell: (t) => <Text hasTabularNumbers>{usesText(t)}</Text> },
    {
      key: 'expiresAt',
      header: 'Ends',
      width: proportional(1.2, { minWidth: 110 }),
      renderCell: (t) => <Text>{t.expiresAt === null ? 'Never' : tokenEnded(t) === 'Expired' ? formatRelative(t.expiresAt) : formatDateTime(t.expiresAt)}</Text>,
    },
    {
      key: 'for',
      header: 'For',
      width: proportional(1.4, { minWidth: 120 }),
      renderCell: (t) => (
        <VStack gap={0.5}>
          {t.device ? <ForDevice id={t.device} device={known?.find((d) => d.id === t.device)} /> : <Text>{shortRef(t.group)}</Text>}
          {t.owner || t.requireApproval ? <Text type="supporting">{[t.owner, t.requireApproval ? 'waits for approval' : ''].filter(Boolean).join(' · ')}</Text> : null}
        </VStack>
      ),
    },
    {
      key: 'actions',
      header: <VisuallyHidden>Actions</VisuallyHidden>,
      width: pixel(96),
      align: 'end',
      renderCell: (t) => (
        <Button label={`Delete ${tokenTitle(t)}`} size="sm" variant="ghost" isDisabled={!!access.deleteLink} tooltip={access.deleteLink} onClick={() => setDeleting(t)}>
          Delete
        </Button>
      ),
    },
  ];

  return (
    <VStack gap={4}>
      <Panel
        title="Links"
        headingId="device-links"
        description="A link lets a laptop in once, or as often as you allow. Deleting one does not touch the devices that used it."
        actions={<Button label="New link" size="sm" variant="secondary" isDisabled={!!access.add} tooltip={access.add} onClick={onNew} />}
      >
        {q.error ? <ErrorBanner error={q.error} /> : null}
        {q.isLoading ? <Loading /> : null}
        {q.data ? (
          <Table<Row> aria-label="Links" density="compact" idKey="id" data={q.data.items} columns={columns} emptyState={<Text color="secondary">No links. “Add a device” makes one.</Text>} />
        ) : null}
        <FormDialog
          isOpen={deleting !== null}
          onClose={() => setDeleting(null)}
          title={deleting ? `Delete ${tokenTitle(deleting)}?` : ''}
          width={460}
          footer={
            <>
              <Button label="Cancel" variant="ghost" onClick={() => setDeleting(null)} />
              <Button label="Delete link" variant="destructive" isLoading={remove.isPending} onClick={() => deleting && remove.mutate(deleting)} />
            </>
          }
        >
          <Text as="p">Nobody can use this link any more. Devices that used it keep working.</Text>
        </FormDialog>
      </Panel>
      {signInLink ? (
        <Panel title="Link for everybody who can sign in" headingId="device-sign-in-link" description="It holds no secret. The laptop shows a code, and its user signs in to this dashboard and enters the code. The link always works, also for many laptops.">
          <CopyText text={signInLink} name="Link for everybody who can sign in" label="Copy link" isWrapped={false} testId="sign-in-link" />
        </Panel>
      ) : null}
    </VStack>
  );
}

/** The device a link was made for, by its name while it is still here. */
function ForDevice({ id, device }: { id: string; device: DeviceInfo | undefined }) {
  return device ? <Link href={deviceHref(device)}>{deviceTitle(device)}</Link> : <Text>Device {id}</Text>;
}
