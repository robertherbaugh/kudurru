// The devices that carry the user name of the signed-in person
// (GET /devices/own). Everybody who can sign in sees and removes his own.
import { Button } from '@astryxdesign/core/Button';
import { proportional, Table, type TableColumn } from '@astryxdesign/core/Table';
import { Text } from '@astryxdesign/core/Text';
import { VisuallyHidden } from '@astryxdesign/core/VisuallyHidden';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { qk, useApi, usePrimaryOnly, useStaticMode } from '../../api/context';
import type { DeviceInfo } from '../../api/types';
import { deviceTitle, platformLabel } from '../../lib/devices';
import { ErrorBanner, Loading } from '../Feedback';
import { useNotify } from '../Feedback';
import { FormDialog } from '../FormDialog';
import { Panel } from '../layout/Page';
import { DeviceHealthLabel, lastSeenText } from './DeviceParts';

type Row = DeviceInfo & Record<string, unknown>;

export function OwnDevices() {
  const api = useApi();
  const qc = useQueryClient();
  const notify = useNotify();
  const primaryOnly = usePrimaryOnly();
  const isStatic = useStaticMode();
  const why = isStatic ? 'Read-only in static mode' : primaryOnly('removeOwnDevice');
  const activateWhy = isStatic ? 'Read-only in static mode' : primaryOnly('activateDevice');
  const q = useQuery({ queryKey: qk.devices('own'), queryFn: () => api.devices.own(), refetchInterval: 30_000 });
  const [removing, setRemoving] = useState<DeviceInfo | null>(null);
  const remove = useMutation({
    mutationFn: (d: DeviceInfo) => api.devices.removeOwn(d.id),
    onSuccess: (_r, d) => {
      notify.success(`Removed ${deviceTitle(d)}`);
      setRemoving(null);
      void qc.invalidateQueries({ queryKey: qk.devices('own') });
      void qc.invalidateQueries({ queryKey: qk.devices('list') });
    },
  });
  const close = () => {
    setRemoving(null);
    remove.reset();
  };

  const columns: TableColumn<Row>[] = [
    { key: 'name', header: 'Device', width: proportional(2, { minWidth: 160 }), renderCell: (d) => <Text weight="semibold">{deviceTitle(d)}</Text> },
    { key: 'health', header: 'Protection', width: proportional(1.6, { minWidth: 150 }), renderCell: (d) => <DeviceHealthLabel device={d} /> },
    { key: 'platform', header: 'System', width: proportional(1, { minWidth: 80 }), renderCell: (d) => <Text>{platformLabel(d.platform)}</Text> },
    { key: 'seen', header: 'Last seen', width: proportional(1.2, { minWidth: 110 }), renderCell: (d) => <Text>{lastSeenText(d)}</Text> },
    {
      key: 'actions',
      header: <VisuallyHidden>Actions</VisuallyHidden>,
      align: 'end',
      width: proportional(1, { minWidth: 100 }),
      renderCell: (d) => (
        <Button label={`Remove ${deviceTitle(d)}`} size="sm" variant="ghost" isDisabled={!!why} tooltip={why} onClick={() => setRemoving(d)}>
          Remove
        </Button>
      ),
    },
  ];

  return (
    <Panel
      title="My devices"
      headingId="own-devices"
      description="The laptops and desktops that belong to you. Your user name is their owner."
      actions={<Button label="Enter a code" size="sm" variant="secondary" href="/devices/activate" isDisabled={!!activateWhy} tooltip={activateWhy ?? 'For a computer that shows a code to confirm'} />}
    >
      {q.error ? <ErrorBanner error={q.error} /> : null}
      {q.isLoading ? <Loading /> : null}
      {q.data ? <Table<Row> aria-label="My devices" density="compact" idKey="id" data={q.data.items} columns={columns} emptyState={<Text color="secondary">No device belongs to you yet.</Text>} /> : null}
      <FormDialog
        isOpen={removing !== null}
        onClose={close}
        title={removing ? `Remove ${deviceTitle(removing)}?` : ''}
        width={460}
        footer={
          <>
            <Button label="Cancel" variant="ghost" onClick={close} />
            <Button label="Remove" variant="destructive" isLoading={remove.isPending} onClick={() => removing && remove.mutate(removing)} />
          </>
        }
      >
        <Text as="p">The device no longer uses the DNS of this server. To use it again, somebody has to add it as a new one.</Text>
        {remove.error ? <ErrorBanner error={remove.error} title="Not removed" /> : null}
      </FormDialog>
    </Panel>
  );
}
