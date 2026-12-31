// The short dialogs about existing devices: reconnect, approve, move and
// revoke. Each works for the devices it is given, from the list or the page of
// one device. Changes of several devices go out as one POST /devices/batch.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { List, ListItem } from '@astryxdesign/core/List';
import { VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';
import { qk, useApi, useCannotReason } from '../../api/context';
import { ApiError } from '../../api/client';
import { useDeviceSetup, useDeviceTokens } from '../../api/devices';
import type { DeviceInfo, DeviceTokenCreated } from '../../api/types';
import { deviceNameError, deviceTitle, listenerPort, platformLabel, readmittingTokens, tokenTitle, usesText } from '../../lib/devices';
import { formatDateTime } from '../../lib/format';
import { ErrorBanner, Loading, useNotify } from '../Feedback';
import { CheckboxField, TextField } from '../fields/TextField';
import { ObjectRefPicker } from '../fields/ObjectRefPicker';
import { FormDialog } from '../FormDialog';
import { BatchReport, useDeviceBatch, type BatchResult } from './deviceBatch';
import { useDeviceAccess } from './DeviceParts';
import { LinkSteps, useReach } from './LinkSteps';

function countText(devices: DeviceInfo[]): string {
  return devices.length === 1 && devices[0] ? deviceTitle(devices[0]) : `${devices.length} devices`;
}

export interface DeviceDialogProps {
  /** Empty: closed. The dialog keeps the devices it opened with. */
  devices: DeviceInfo[];
  onClose: () => void;
  /** After every run, with the devices that are as they were: none after a complete success. */
  onDone?: ((left: DeviceInfo[]) => void) | undefined;
}

/** The devices a dialog still has to change. After a run that did not reach all of them it stays open for the rest. */
function useRest(all: DeviceInfo[], onClose: () => void, onDone: DeviceDialogProps['onDone']) {
  const [devices, setDevices] = useState(all);
  const take = (result: BatchResult | undefined) => {
    const left = result?.left ?? [];
    onDone?.(left);
    if (left.length) setDevices(left);
    else onClose();
  };
  return { devices, take };
}

// Reconnect ------------------------------------------------------------------

/** A link for a device that exists: it keeps its name, its group and its place in the license. */
export function ReconnectDialog({ device, onClose }: { device: DeviceInfo | null; onClose: () => void }) {
  return device ? <Reconnect key={device.id} device={device} onClose={onClose} /> : null;
}

function Reconnect({ device, onClose }: { device: DeviceInfo; onClose: () => void }) {
  const api = useApi();
  const qc = useQueryClient();
  const cannot = useCannotReason();
  const setup = useDeviceSetup({ refetchInterval: false });
  const reach = useReach(setup.data?.endpoints ?? [], !cannot('settings', 'write'), setup.data ? listenerPort(setup.data) : '');
  // The device as it was when the dialog opened: its new credential tells that the link was used.
  const [before] = useState(device);
  const [created, setCreated] = useState<DeviceTokenCreated>();
  const [error, setError] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  const create = useCallback(async () => {
    setBusy(true);
    setError(undefined);
    try {
      setCreated(await api.devices.createToken({ device: device.id }));
      void qc.invalidateQueries({ queryKey: qk.devices('tokens') });
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }, [api, qc, device.id]);
  const asked = useRef(false);
  useEffect(() => {
    if (asked.current) return;
    asked.current = true;
    void create();
  }, [create]);

  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title={`Reconnect ${deviceTitle(device)}`}
      subtitle="A new link for the same device"
      width={680}
      isDirty={!!created}
      footer={<Button label={created ? 'Done' : 'Close'} variant={created ? 'primary' : 'secondary'} onClick={onClose} />}
    >
      <Text as="p">Use this when the laptop was reinstalled, or when it no longer finds this server. It keeps its name and its group, and the old key of the laptop stops working when the new link is used.</Text>
      {error ? <ErrorBanner error={error} title="The link could not be created" /> : null}
      {created ? <LinkSteps created={created} device={before} reach={reach} renewal={{ run: () => void create(), isBusy: busy }} /> : error ? null : <Loading />}
    </FormDialog>
  );
}

// Approve --------------------------------------------------------------------

/** Lets waiting devices in; one device can get its name, owner and group first. */
export function ApproveDialog({ devices, ...rest }: DeviceDialogProps) {
  return devices.length ? <Approve key={devices.map((d) => d.id).join()} devices={devices} {...rest} /> : null;
}

function Approve({ devices: all, onClose, onDone }: DeviceDialogProps) {
  const api = useApi();
  const qc = useQueryClient();
  const notify = useNotify();
  const batch = useDeviceBatch();
  const { devices, take } = useRest(all, onClose, onDone);
  const one = all.length === 1 ? all[0] : undefined;
  const [name, setName] = useState(one?.name ?? '');
  const [owner, setOwner] = useState(one?.owner ?? '');
  const [group, setGroup] = useState(one?.group ?? '');
  const nameError = one ? deviceNameError(name) : null;
  const approveOne = useMutation({
    mutationFn: (d: DeviceInfo) => api.devices.approve(d.id, { uid: d.uid, ...(name !== d.name ? { name } : {}), ...(owner !== d.owner ? { owner } : {}), ...(group && group !== d.group ? { group } : {}) }),
    onSuccess: (d) => {
      notify.success(`Approved ${deviceTitle(d)}`);
      void qc.invalidateQueries({ queryKey: qk.devices() });
      take(undefined);
    },
  });
  const submit = () => {
    if (one) {
      if (!nameError) approveOne.mutate(one);
    } else {
      batch.mutate({ action: 'approve', devices, ...(group ? { group } : {}), done: 'Approved' }, { onSuccess: take });
    }
  };
  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title={`Approve ${countText(devices)}?`}
      width={520}
      onSubmit={submit}
      noValidate
      footer={
        <>
          <Button label="Cancel" variant="ghost" onClick={onClose} />
          <Button type="submit" label="Approve" variant="primary" isLoading={approveOne.isPending || batch.isPending} />
        </>
      }
    >
      <Text as="p">{one ? `${platformLabel(one.platform)}, added ${formatDateTime(one.enrolledAt)}. ` : ''}Approve only a device you know. It then uses the DNS of this server and counts for the license.</Text>
      <BatchReport result={batch.data} />
      {approveOne.error ? <ErrorBanner error={approveOne.error} title="The device was not approved" /> : null}
      {one ? (
        <>
          <TextField label="Name" value={name} onChange={setName} mono error={nameError ?? undefined} help="The query log shows this name." />
          <TextField label="Owner" value={owner} onChange={setOwner} isOptional />
        </>
      ) : null}
      <ObjectRefPicker kind="clientgroups" label="Group" value={group ? [group] : []} onChange={(v) => setGroup(v[0] ?? '')} emptyLabel={one ? undefined : 'Keep the group of each device'} />
    </FormDialog>
  );
}

// Move -----------------------------------------------------------------------

export function MoveDialog({ devices, ...rest }: DeviceDialogProps) {
  return devices.length ? <Move key={devices.map((d) => d.id).join()} devices={devices} {...rest} /> : null;
}

function Move({ devices: all, onClose, onDone }: DeviceDialogProps) {
  const batch = useDeviceBatch();
  const { devices, take } = useRest(all, onClose, onDone);
  const [group, setGroup] = useState('');
  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title={`Move ${countText(devices)} to another group`}
      width={460}
      onSubmit={() => {
        if (!group) return;
        batch.mutate({ action: 'move', devices, group, done: 'Moved' }, { onSuccess: take });
      }}
      footer={
        <>
          <Button label="Cancel" variant="ghost" onClick={onClose} />
          <Button type="submit" label="Move" variant="primary" isLoading={batch.isPending} isDisabled={!group} />
        </>
      }
    >
      <ObjectRefPicker kind="clientgroups" label="Group" value={group ? [group] : []} onChange={(v) => setGroup(v[0] ?? '')} description="The policies of this group apply from the next query on." />
      <BatchReport result={batch.data} />
    </FormDialog>
  );
}

// Revoke ---------------------------------------------------------------------

/**
 * Removes devices for good. A link that enrolled one of them and has uses left
 * would let the same machine in again, so the dialog names it and offers to
 * delete it too (2.2).
 */
export function RevokeDialog({ devices, ...rest }: DeviceDialogProps) {
  return devices.length ? <Revoke key={devices.map((d) => d.id).join()} devices={devices} {...rest} /> : null;
}

/** Runs a deletion. What somebody else has just deleted is gone as well. */
async function deleted(request: Promise<unknown>): Promise<void> {
  try {
    await request;
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 404)) throw err;
  }
}

function Revoke({ devices: all, onClose, onDone }: DeviceDialogProps) {
  const api = useApi();
  const qc = useQueryClient();
  const notify = useNotify();
  const access = useDeviceAccess();
  const batch = useDeviceBatch();
  const { devices, take } = useRest(all, onClose, onDone);
  const tokens = useDeviceTokens();
  const [keep, setKeep] = useState<ReadonlySet<string>>(new Set());
  const open = readmittingTokens(devices, tokens.data?.items ?? []);
  const doomed = access.deleteLink ? [] : open.filter((t) => !keep.has(t.id));

  const revoke = useMutation({
    mutationFn: async () => {
      // The links first: between the two steps the machine could enroll again.
      for (const t of doomed) await deleted(api.devices.deleteToken(t.id));
      if (devices.length !== 1 || !devices[0]) return batch.mutateAsync({ action: 'revoke', devices, done: 'Revoked' });
      await deleted(api.devices.revoke(devices[0].id));
      notify.success(`Revoked ${countText(devices)}`);
      return undefined;
    },
    onSuccess: (result) => {
      // Not the revoked device itself: its page, which is still open here, would read it again for a 404.
      for (const d of devices) qc.removeQueries({ queryKey: qk.devices('get', d.id), type: 'inactive' });
      take(result);
    },
    onSettled: () => {
      // Also after a failure: the links may be gone already.
      void qc.invalidateQueries({ queryKey: qk.devices('list') });
      void qc.invalidateQueries({ queryKey: qk.devices('tokens') });
      void qc.invalidateQueries({ queryKey: qk.devices('own') });
      void qc.invalidateQueries({ queryKey: qk.license });
    },
  });

  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title={`Revoke ${countText(devices)}?`}
      width={520}
      footer={
        <>
          <Button label="Cancel" variant="ghost" onClick={onClose} />
          <Button label="Revoke" variant="destructive" isLoading={revoke.isPending} isDisabled={tokens.isLoading} onClick={() => revoke.mutate()} />
        </>
      }
    >
      <VStack gap={2}>
        <Text as="p">This server refuses {devices.length === 1 ? 'the device' : 'these devices'} from the next query on, and the record is deleted. To use a revoked device again you add it as a new one.</Text>
        <Text as="p">The agent on it stays installed. Without this server it uses the DNS of the network, or none if its group is set to block.</Text>
      </VStack>
      {devices.length > 1 ? (
        <List density="compact" listStyle="disc">
          {devices.slice(0, 10).map((d) => (
            <ListItem key={d.id} label={deviceTitle(d)} />
          ))}
          {devices.length > 10 ? <ListItem label={`and ${devices.length - 10} more`} /> : null}
        </List>
      ) : null}
      {open.length ? (
        <Banner
          status="warning"
          title={open.length === 1 && open[0] ? `The link “${tokenTitle(open[0])}” still works` : 'Links of these devices still work'}
          description="Somebody who has the link can add the same machine again as a new device."
          collapsible={false}
        >
          <VStack gap={2}>
            {open.map((t) => (
              <CheckboxField
                key={t.id}
                label={`Delete the link “${tokenTitle(t)}” too`}
                help={`Used ${usesText(t)}.${access.deleteLink ? ` ${access.deleteLink}.` : ''}`}
                value={!access.deleteLink && !keep.has(t.id)}
                isDisabled={!!access.deleteLink}
                onChange={(on) => {
                  const next = new Set(keep);
                  if (on) next.delete(t.id);
                  else next.add(t.id);
                  setKeep(next);
                }}
              />
            ))}
          </VStack>
        </Banner>
      ) : null}
      {tokens.error ? (
        <Banner
          status="warning"
          title="The links could not be read"
          description={`A link that enrolled ${devices.length === 1 ? 'this device' : 'one of these devices'} may still let the same machine in as a new device. Look at the tab Links on the Devices page afterwards.`}
          collapsible={false}
        />
      ) : null}
      {revoke.error ? <ErrorBanner error={revoke.error} title="Not revoked" /> : null}
      <BatchReport result={batch.data} />
    </FormDialog>
  );
}
