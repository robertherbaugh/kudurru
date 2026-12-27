// One managed device (/devices/:id): how it is doing, who it belongs to, what
// it reported, and how to reconnect, disable or revoke it. The reports are what
// the device says about itself, and the page words them so.
import { Badge } from '@astryxdesign/core/Badge';
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Grid } from '@astryxdesign/core/Grid';
import { Link } from '@astryxdesign/core/Link';
import { MetadataList, MetadataListItem } from '@astryxdesign/core/MetadataList';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { StatusDot } from '@astryxdesign/core/StatusDot';
import { proportional, Table, type TableColumn } from '@astryxdesign/core/Table';
import { Text } from '@astryxdesign/core/Text';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError } from '../api/client';
import { qk, useApi, useCan } from '../api/context';
import { useDevice, useDevices, useDeviceSetup } from '../api/devices';
import type { DeviceInfo, DeviceSetup } from '../api/types';
import { CopyText } from '../components/CopyText';
import { ApproveDialog, ReconnectDialog, RevokeDialog } from '../components/devices/DeviceDialogs';
import { useDeviceAccess } from '../components/devices/DeviceParts';
import { EditableSection } from '../components/EditableSection';
import { ErrorBanner, errorText, Loading, useNotify } from '../components/Feedback';
import { ObjectRefPicker } from '../components/fields/ObjectRefPicker';
import { TextField } from '../components/fields/TextField';
import { Page, PageHeader, Panel } from '../components/layout/Page';
import {
  addressText,
  currentReasonText,
  DEVICE_NAME_PREFIX,
  deviceHealth,
  deviceNameError,
  deviceTitle,
  endpointReasonText,
  enrolledViaText,
  platformLabel,
  reachedFromOutside,
  reasonText,
  strictText,
  tamperText,
} from '../lib/devices';
import { formatDateTime, formatRelative } from '../lib/format';
import { clientHref, objectHref, shortRef } from '../lib/policies';
import { useNavigate } from '../lib/router';
import type { PageProps } from '../routes';

const BACK = { href: '/devices', label: 'Devices' };

export default function DeviceDetailPage({ params }: PageProps) {
  const id = params.id ?? '';
  const api = useApi();
  const can = useCan();
  const qc = useQueryClient();
  const notify = useNotify();
  const navigate = useNavigate();
  const q = useDevice(id);
  const setup = useDeviceSetup();
  const seats = useDevices({ limit: 1 }).data?.enrollment;
  const access = useDeviceAccess(seats);
  const [dialog, setDialog] = useState<'reconnect' | 'approve' | 'revoke' | null>(null);
  const device = q.data;

  const save = async (change: Partial<Pick<DeviceInfo, 'name' | 'displayName' | 'owner' | 'group'>> & { state?: 'active' | 'disabled' }) => {
    if (!device) return;
    const next = await api.devices.update(device.id, { uid: device.uid, resourceVersion: device.resourceVersion, ...change });
    qc.setQueryData(qk.devices('get', id), next);
    void qc.invalidateQueries({ queryKey: qk.devices('list') });
  };
  const toggle = useMutation({
    mutationFn: (state: 'active' | 'disabled') => save({ state }),
    onSuccess: (_r, state) => notify.success(state === 'disabled' ? 'The device is disabled' : 'The device is enabled'),
    onError: (err) => {
      notify.error(err, 'The device was not changed');
      void qc.invalidateQueries({ queryKey: qk.devices('get', id) });
    },
  });

  if (!can('devices', 'read')) {
    return (
      <Page>
        <PageHeader title="Device" back={BACK} />
        <Banner status="warning" title="Not permitted" description="Seeing devices needs devices.read." />
      </Page>
    );
  }
  // Also when it was on the screen until now: somebody else revoked it.
  const gone = q.error instanceof ApiError && q.error.status === 404;
  if (gone || (q.error && !device)) {
    return (
      <Page>
        <PageHeader title="Device" back={BACK} />
        {gone ? <Banner status="info" title="This device does not exist" description="It was revoked, or the agent on it was removed." collapsible={false} /> : <ErrorBanner error={q.error} />}
      </Page>
    );
  }
  if (!device) return <Loading />;

  const fromFile = device.enrolledVia === 'file';
  const readOnly = fromFile ? 'This device comes from a file on the server. Change it there.' : undefined;
  const health = deviceHealth(device);
  const logKey = `${DEVICE_NAME_PREFIX}${device.name}`;

  return (
    <Page>
      <PageHeader
        title={deviceTitle(device)}
        back={BACK}
        meta={
          <>
            <StatusDot variant={health.tone} label={health.label} />
            <Text size="sm">{health.label}</Text>
            <Text size="sm">{device.kind === 'profile' ? 'Profile' : platformLabel(device.platform)}</Text>
            <Text size="sm">{device.status ? `last seen ${formatRelative(device.status.lastSeen)}` : 'never seen'}</Text>
          </>
        }
        actions={
          <>
            {can('querylog', 'read') ? <Button label="Query log" variant="ghost" href={`/queries?client=${encodeURIComponent(logKey)}`} /> : null}
            {can('clients', 'read') ? <Button label="As a client" variant="ghost" href={clientHref(logKey)} tooltip="Its queries, policies and client group" /> : null}
            {device.state === 'pending' ? (
              <Button label="Approve" variant="primary" isDisabled={!!access.approve} tooltip={access.approve} onClick={() => setDialog('approve')} />
            ) : (
              <>
                {device.kind === 'agent' ? (
                  <Button
                    label="Reconnect"
                    variant="secondary"
                    isDisabled={!!(readOnly ?? access.relink) || device.state === 'disabled'}
                    tooltip={readOnly ?? access.relink ?? (device.state === 'disabled' ? 'Enable the device first' : 'A new link for this device')}
                    onClick={() => setDialog('reconnect')}
                  />
                ) : null}
                <Button
                  label={device.state === 'disabled' ? 'Enable' : 'Disable'}
                  variant="secondary"
                  isLoading={toggle.isPending}
                  isDisabled={!!(readOnly ?? access.edit)}
                  tooltip={readOnly ?? access.edit ?? (device.state === 'disabled' ? undefined : 'Refuses the device until it is enabled again. It still counts for the license.')}
                  onClick={() => toggle.mutate(device.state === 'disabled' ? 'active' : 'disabled')}
                />
              </>
            )}
            <Button label="Revoke" variant="destructive" isDisabled={!!(readOnly ?? access.revoke)} tooltip={readOnly ?? access.revoke} onClick={() => setDialog('revoke')} />
          </>
        }
      />
      {readOnly ? <Banner status="info" title="Read-only" description={readOnly} collapsible={false} /> : null}

      <Grid columns={{ minWidth: 420, repeat: 'fit' }} gap={4}>
        <ProtectionPanel device={device} setup={setup.data} />
        <EditableSection<Details>
          title="Details"
          value={{ displayName: device.displayName, name: device.name, owner: device.owner, group: device.group }}
          readOnlyReason={readOnly ?? access.edit}
          testId="device-details"
          view={<DetailsView device={device} />}
          edit={(d, set, showErrors) => <DetailsForm draft={d} onChange={set} showErrors={showErrors} />}
          validate={(d) => deviceNameError(d.name)}
          onSave={async (d) => {
            const was = { displayName: device.displayName, name: device.name, owner: device.owner, group: device.group };
            await save(Object.fromEntries(Object.entries(d).filter(([k, v]) => v !== was[k as keyof Details])));
            notify.success(`Saved ${d.displayName || d.name}`);
          }}
        />
      </Grid>
      {device.status && device.kind === 'agent' ? <Reports device={device} setup={setup.data} /> : null}
      <Panel title="Keys" headingId="device-keys" description="How this device proves who it is. The keys themselves are not stored on the server and cannot be shown.">
        <VStack gap={2}>
          {device.credentials.length ? (
            device.credentials.map((c) => (
              <HStack key={c.id} gap={3} vAlign="center" wrap="wrap">
                <Text type="code">{c.id}</Text>
                <Text type="supporting">
                  since {formatDateTime(c.createdAt)}
                  {c.form === 'path' ? ', part of the address in the profile' : ''}
                </Text>
                {c.expiresAt ? <Badge variant="neutral" label={`replaced, ends ${formatRelative(c.expiresAt)}`} /> : null}
              </HStack>
            ))
          ) : (
            <Text color="secondary">None yet.</Text>
          )}
        </VStack>
      </Panel>
      {device.kind === 'agent' ? <RemovalCode device={device} reason={access.removalCode} /> : null}

      <ReconnectDialog device={dialog === 'reconnect' ? device : null} onClose={() => setDialog(null)} />
      <ApproveDialog devices={dialog === 'approve' ? [device] : []} onClose={() => setDialog(null)} />
      <RevokeDialog devices={dialog === 'revoke' ? [device] : []} onClose={() => setDialog(null)} onDone={() => navigate('/devices')} />
    </Page>
  );
}

function ProtectionPanel({ device, setup }: { device: DeviceInfo; setup: DeviceSetup | undefined }) {
  const health = deviceHealth(device);
  const s = device.status;
  const endpoint = setup?.endpoints.find((e) => e.id === s?.endpoint);
  const outside = reachedFromOutside(device, setup?.endpoints ?? []);
  // The agent reports what it tried since it joined its network, so at home its own proof is gone.
  // The server remembers when the last device came in, whichever it was.
  const anyOutside = outside ?? setup?.outside.lastSeen ?? undefined;
  const hasPublic = setup?.endpoints.some((e) => e.scope === 'public');
  return (
    <Panel title="Protection" headingId="device-protection">
      <VStack gap={3}>
        <Text as="p" data-testid="device-protection">
          <Text weight="semibold">{health.label}.</Text> {health.text}
          {s?.reason && device.state === 'active' ? ` ${currentReasonText(s.reason)}` : ''}
        </Text>
        {s ? (
          <MetadataList>
            {s.since ? <MetadataListItem label="Since">{formatDateTime(s.since)}</MetadataListItem> : null}
            <MetadataListItem label="Last seen">{formatDateTime(s.lastSeen)}</MetadataListItem>
            {s.address ? <MetadataListItem label="From address">{s.address}</MetadataListItem> : null}
            {endpoint ? <MetadataListItem label="Uses this server at">{addressText(endpoint.dns, endpoint.scope)}</MetadataListItem> : null}
            {device.kind === 'agent' && hasPublic ? <MetadataListItem label="Reached from outside">{anyOutside ? `${formatDateTime(anyOutside)}${outside ? '' : ', by one of the devices'}` : 'Not yet'}</MetadataListItem> : null}
            {s.node ? <MetadataListItem label="Seen by node">{s.node}</MetadataListItem> : null}
          </MetadataList>
        ) : null}
        {device.kind === 'agent' && setup?.enabled && !hasPublic ? (
          <Text type="supporting" as="p">
            This server has no address for devices that are away from home. Add one with “Add a device”.
          </Text>
        ) : null}
        {device.kind === 'agent' && hasPublic && s && !anyOutside ? (
          <Text type="supporting" as="p">
            To test the way from outside, turn off Wi-Fi on the laptop and use a phone&apos;s hotspot. The result appears here.
          </Text>
        ) : null}
      </VStack>
    </Panel>
  );
}

type Details = Pick<DeviceInfo, 'displayName' | 'name' | 'owner' | 'group'>;

function DetailsView({ device }: { device: DeviceInfo }) {
  return (
    <MetadataList>
      <MetadataListItem label="Display name">{device.displayName || '–'}</MetadataListItem>
      <MetadataListItem label="Name in the query log">{device.name}</MetadataListItem>
      <MetadataListItem label="Owner">{device.owner || '–'}</MetadataListItem>
      <MetadataListItem label="Group">
        <Link href={objectHref('groups', device.group)}>{shortRef(device.group)}</Link>
      </MetadataListItem>
      <MetadataListItem label="System">
        {platformLabel(device.platform)}
        {device.status?.osVersion ? ` ${device.status.osVersion}` : ''}
      </MetadataListItem>
      {device.status?.agentVersion ? <MetadataListItem label="Agent">{device.status.agentVersion}</MetadataListItem> : null}
      <MetadataListItem label="Added">{formatDateTime(device.enrolledAt)}</MetadataListItem>
      <MetadataListItem label="Added with">{enrolledViaText(device)}</MetadataListItem>
      <MetadataListItem label="ID">
        <Text type="code">{device.id}</Text>
      </MetadataListItem>
    </MetadataList>
  );
}

function DetailsForm({ draft, onChange, showErrors }: { draft: Details; onChange: (d: Details) => void; showErrors: boolean }) {
  return (
    <>
      <TextField label="Display name" value={draft.displayName} onChange={(displayName) => onChange({ ...draft, displayName })} />
      <TextField
        label="Name in the query log"
        value={draft.name}
        onChange={(name) => onChange({ ...draft, name })}
        mono
        error={(showErrors || draft.name !== '') && deviceNameError(draft.name) ? (deviceNameError(draft.name) ?? undefined) : undefined}
        help="Older entries of the query log keep the old name."
      />
      <TextField label="Owner" value={draft.owner} onChange={(owner) => onChange({ ...draft, owner })} isOptional help="A person who signs in under this name can see and remove the device." />
      <ObjectRefPicker kind="clientgroups" label="Group" value={draft.group ? [draft.group] : []} onChange={(v) => onChange({ ...draft, group: v[0] ?? draft.group })} description="Its policies and its settings for devices apply." />
    </>
  );
}

type EndpointRow = { id: string; address: string; ok: boolean; reason: string; checkedAt: string } & Record<string, unknown>;
type EventRow = { id: string; when: string; what: string } & Record<string, unknown>;

const EVENT_COLUMNS: TableColumn<EventRow>[] = [
  { key: 'when', header: 'When', width: proportional(1, { minWidth: 160 }), renderCell: (e) => <Text>{e.when}</Text> },
  { key: 'what', header: 'What', width: proportional(2, { minWidth: 200 }), renderCell: (e) => <Text>{e.what}</Text> },
];

const NONE = <Text color="secondary">None reported.</Text>;

/** "Less than a minute", "4 minutes", "2 hours": how long a gap was. */
function lengthText(from: string, to: string): string {
  const ms = Date.parse(to) - Date.parse(from);
  if (ms < 60_000) return 'Less than a minute';
  const minutes = Math.round(ms / 60_000);
  if (minutes < 120) return `${minutes} minute${minutes === 1 ? '' : 's'}`;
  const hours = Math.round(minutes / 60);
  return hours < 48 ? `${hours} hours` : `${Math.round(hours / 24)} days`;
}

function Reports({ device, setup }: { device: DeviceInfo; setup: DeviceSetup | undefined }) {
  const s = device.status;
  if (!s || !s.agentVersion) return null;
  const endpoints: EndpointRow[] = s.endpoints.map((e) => {
    const saved = setup?.endpoints.find((x) => x.id === e.id);
    return { id: e.id, address: saved ? addressText(saved.dns, saved.scope) : e.id, ok: e.ok, reason: e.reason, checkedAt: e.checkedAt };
  });
  const gaps: EventRow[] = [...s.gaps].reverse().map((g, i) => ({ id: `gap-${i}`, when: formatDateTime(g.from), what: `${lengthText(g.from, g.to)}: ${reasonText(g.reason)}` }));
  const tamper: EventRow[] = [...s.tamper].reverse().map((t, i) => ({ id: `tamper-${i}`, when: formatDateTime(t.at), what: tamperText(t.kind) }));
  const columns: TableColumn<EndpointRow>[] = [
    { key: 'address', header: 'Address of this server', width: proportional(2, { minWidth: 180 }), renderCell: (e) => <Text type="code">{e.address}</Text> },
    {
      key: 'ok',
      header: 'Result',
      width: proportional(2, { minWidth: 160 }),
      renderCell: (e) => (
        <HStack gap={2} vAlign="center">
          <StatusDot variant={e.ok ? 'success' : 'neutral'} label={e.ok ? 'Reached' : 'Not reached'} />
          <Text>{e.ok ? 'Reached' : endpointReasonText(e.reason)}</Text>
        </HStack>
      ),
    },
    { key: 'checkedAt', header: 'Last tried', width: proportional(1.4, { minWidth: 140 }), renderCell: (e) => <Text>{formatDateTime(e.checkedAt)}</Text> },
  ];
  return (
    <Panel title="Reports of the device" headingId="device-reports" description="What the device said about itself. The server cannot check it.">
      <VStack gap={4}>
        <MetadataList columns="multi">
          <MetadataListItem label="Strict mode">{strictText(s.strict)}</MetadataListItem>
        </MetadataList>
        {endpoints.length ? (
          <VStack gap={1}>
            <Text weight="semibold">Ways to this server</Text>
            <Table<EndpointRow> aria-label="Ways to this server" density="compact" idKey="id" data={endpoints} columns={columns} />
          </VStack>
        ) : null}
        <VStack gap={1}>
          <Text weight="semibold">Times without protection</Text>
          {gaps.length ? <Table<EventRow> aria-label="Times without protection" density="compact" idKey="id" data={gaps} columns={EVENT_COLUMNS} /> : NONE}
        </VStack>
        <VStack gap={1}>
          <Text weight="semibold">Changes against the agent</Text>
          {tamper.length ? <Table<EventRow> aria-label="Changes against the agent" density="compact" idKey="id" data={tamper} columns={EVENT_COLUMNS} /> : NONE}
        </VStack>
      </VStack>
    </Panel>
  );
}

/** The code is read only on a click, because each read is written to the audit log. */
function RemovalCode({ device, reason }: { device: DeviceInfo; reason: string | undefined }) {
  const api = useApi();
  const [error, setError] = useState<string>();
  const show = useMutation({ mutationFn: () => api.devices.removalCode(device.id), gcTime: 0, onError: (err) => setError(errorText(err)), onMutate: () => setError(undefined) });
  return (
    <Panel
      title="Removal code"
      headingId="device-removal-code"
      description="In a group with “Ask for a code”, the agent on this device asks for this code before it is stopped, paused or removed. It guards against curiosity: an administrator of the laptop can still remove the agent. Showing the code is written to the audit log."
      actions={show.data ? undefined : <Button label="Show code" size="sm" variant="secondary" isDisabled={!!reason} tooltip={reason} isLoading={show.isPending} onClick={() => show.mutate()} />}
    >
      {error ? <Banner status="error" title="The code could not be read" description={error} collapsible={false} /> : null}
      {show.data ? <CopyText text={show.data.code} name="Removal code" label="Copy code" testId="removal-code" /> : null}
    </Panel>
  );
}
