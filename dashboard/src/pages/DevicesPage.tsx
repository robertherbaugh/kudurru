// Managed devices (/devices, dev-docs/device-agent.md 2 and 8): the laptops and
// desktops whose DNS stays on this server on any network. Everything about
// devices that are enrolled works without a license key; only adding one needs
// it, so the page locks completely only while there is nothing to manage.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Card } from '@astryxdesign/core/Card';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Link } from '@astryxdesign/core/Link';
import { MoreMenu } from '@astryxdesign/core/MoreMenu';
import { HStack, StackItem, VStack } from '@astryxdesign/core/Stack';
import { proportional, Table, useTableSelection, useTableSelectionState, type TableColumn } from '@astryxdesign/core/Table';
import { Tab, TabList } from '@astryxdesign/core/TabList';
import { Text } from '@astryxdesign/core/Text';
import { useInfiniteQuery } from '@tanstack/react-query';
import { Laptop } from 'lucide-react';
import { useDeferredValue, useMemo, useState } from 'react';
import { canAnyScope, qk, useApi, useCan, useClusterRoleKnown, useSession } from '../api/context';
import { useDevices, useDeviceSetup } from '../api/devices';
import type { DeviceInfo } from '../api/types';
import { AddDeviceDialog } from '../components/devices/AddDeviceDialog';
import { BatchReport, useDeviceBatch, type BatchRequest } from '../components/devices/deviceBatch';
import { ApproveDialog, MoveDialog, RevokeDialog } from '../components/devices/DeviceDialogs';
import { DeviceHealthLabel, lastSeenText, useDeviceAccess } from '../components/devices/DeviceParts';
import { OwnDevices } from '../components/devices/OwnDevices';
import { ProfileDialog } from '../components/devices/ProfileDialog';
import { TokensPanel } from '../components/devices/TokensPanel';
import { WaitingDevicesNotice } from '../components/devices/WaitingDevices';
import { FeatureLocked, KeyLinks } from '../components/FeatureLocked';
import { ErrorBanner, Loading } from '../components/Feedback';
import { ObjectRefPicker } from '../components/fields/ObjectRefPicker';
import { SelectField } from '../components/fields/SelectField';
import { TextField } from '../components/fields/TextField';
import { Page, PageHeader } from '../components/layout/Page';
import { deviceHref, deviceTitle, platformLabel, seatsLabel, seatsLock, STATE_OPTIONS } from '../lib/devices';
import { formatExact } from '../lib/format';
import { LICENSE_KEY_HREF } from '../lib/license';
import { objectHref, shortRef } from '../lib/policies';
import { useSearchParams } from '../lib/router';

const DESCRIPTION = 'Laptops and desktops that keep the DNS of this server on every network, with the policies of their client group.';

export default function DevicesPage() {
  const can = useCan();
  const { data: me } = useSession();
  if (!can('devices', 'read')) {
    // The person's own devices need no more than a sign-in.
    return (
      <Page>
        <PageHeader title="Devices" description={DESCRIPTION} />
        {me && canAnyScope(me, 'devices', 'own') ? <OwnDevices /> : <Banner status="warning" title="Not permitted" description="Seeing devices needs devices.read." />}
      </Page>
    );
  }
  return <Fleet />;
}

/** The page of somebody who may see every device. */
function Fleet() {
  const [sp, setParams] = useSearchParams();
  const tab = sp.get('tab') ?? 'devices';
  const setup = useDeviceSetup();
  // One unfiltered row answers whether anything is enrolled, and carries the seats.
  const first = useDevices({ limit: 1 });
  const seats = first.data?.enrollment;
  const lock = seatsLock(seats);
  const access = useDeviceAccess(seats);
  const adding = sp.get('add');
  const [profile, setProfile] = useState(false);
  const setAdding = (v: string | null) => setParams({ add: v });
  // Decided when the dialog opens, also by a link to ?add=1: the device that
  // takes the last seat of the license must not close it.
  const roleKnown = useClusterRoleKnown();
  const [open, setOpen] = useState(false);
  const mayOpen = adding !== null && (open || (roleKnown && !!seats && !access.add));
  if (open !== mayOpen) setOpen(mayOpen);

  // A list that was read once stays: the dialog on this page holds a link that is shown only once.
  if (first.error && !first.data) {
    return (
      <Page>
        <PageHeader title="Devices" description={DESCRIPTION} />
        <ErrorBanner error={first.error} />
      </Page>
    );
  }
  if (!first.data) return <Loading />;
  const none = first.data.items.length === 0;

  if (none && lock && seats && !seats.allowed) {
    return (
      <Page>
        <PageHeader title="Devices" description={DESCRIPTION} />
        <FeatureLocked feature="devices" lock={lock} asksForKey hasNoKey={seats.reason === 'no_license'} />
      </Page>
    );
  }

  const isOff = !none && setup.data?.enabled === false;
  const failed = setup.data?.listener.state === 'failed' ? setup.data.listener : undefined;
  return (
    <Page>
      <PageHeader
        title="Devices"
        meta={
          seats ? (
            <Text size="sm" data-testid="device-seats">
              {seatsLabel(seats)}
            </Text>
          ) : null
        }
        description={DESCRIPTION}
        actions={
          <>
            <MoreMenu label="More ways to add a device" items={[{ label: 'Create a profile (weaker)', onClick: () => setProfile(true), isDisabled: !!access.profile }]} />
            <Button label="Add a device" variant="primary" isDisabled={!!access.add} tooltip={access.add} onClick={() => setAdding('1')} />
          </>
        }
      />
      {lock ? (
        <Banner
          status={seats?.reason === 'limit_reached' ? 'info' : 'warning'}
          title={lock.title}
          description={lock.description}
          endContent={seats?.reason === 'no_license' ? <KeyLinks /> : <Link href={LICENSE_KEY_HREF}>{seats?.reason === 'limit_reached' ? 'View license' : 'Enter a license key'}</Link>}
          collapsible={false}
          data-testid="device-lock"
        />
      ) : null}
      {first.error ? <ErrorBanner error={first.error} title="This page may be out of date" /> : null}
      {isOff ? (
        <Banner
          status="warning"
          title="Managed devices are turned off"
          description="The devices in this list get no DNS from this server and use the DNS of the network they are in, or none if their group is set to block."
          endContent={<Link href="/settings?view=expert&q=devices.enabled">Turn them on in Settings</Link>}
          collapsible={false}
          data-testid="devices-off"
        />
      ) : null}
      {failed ? (
        <Banner status="error" title="Laptops cannot reach this server" description={`It cannot listen on ${failed.address}: ${failed.error}. Laptops use the DNS of the network they are in until this works.`} collapsible={false} />
      ) : null}
      <TabList value={tab} onChange={(v) => setParams({ tab: v === 'devices' ? null : v })}>
        <Tab value="devices" label="Devices" />
        <Tab value="links" label="Links" />
        <Tab value="mine" label="My devices" />
      </TabList>
      {tab === 'links' ? <TokensPanel seats={seats} onNew={() => setAdding('link')} /> : tab === 'mine' ? <OwnDevices /> : <DeviceTable isEmpty={none} addReason={access.add} onAdd={() => setAdding('1')} />}
      <AddDeviceDialog isOpen={open} isAdvanced={adding === 'link'} onClose={() => setAdding(null)} />
      <ProfileDialog isOpen={profile} onClose={() => setProfile(false)} />
    </Page>
  );
}

/** The first page is there quickly; whoever wants more has a fleet and gets the rest in large steps. */
const PAGE_SIZE = 100;
const NEXT_PAGE_SIZE = 500;

type Row = DeviceInfo & Record<string, unknown>;

function DeviceTable({ isEmpty, addReason, onAdd }: { isEmpty: boolean; addReason: string | undefined; onAdd: () => void }) {
  const api = useApi();
  const [sp, setParams] = useSearchParams();
  const search = sp.get('q') ?? '';
  const state = sp.get('state') ?? '';
  const group = sp.get('group') ?? '';
  const filter = useDeferredValue(search.trim());
  const [selected, setSelected] = useState<Set<string>>(new Set());
  // With the devices it opened for: the list changes behind it while it works.
  const [dialog, setDialog] = useState<{ kind: 'approve' | 'move' | 'revoke'; devices: DeviceInfo[] } | null>(null);
  const batch = useDeviceBatch();

  const q = useInfiniteQuery({
    queryKey: qk.devices('list', 'pages', filter, state, group),
    queryFn: ({ pageParam }) => api.devices.list({ q: filter, state, group, limit: pageParam ? NEXT_PAGE_SIZE : PAGE_SIZE, continue: pageParam }),
    initialPageParam: '',
    getNextPageParam: (last) => last.continue || undefined,
    refetchInterval: 30_000,
    enabled: !isEmpty,
  });
  const latest = q.data?.pages.at(-1);
  const access = useDeviceAccess(latest?.enrollment);
  const rows = useMemo(() => (q.data?.pages ?? []).flatMap((p) => p.items) as Row[], [q.data]);
  const missing = (latest?.nodes ?? []).filter((n) => !n.ok);

  const { selectionConfig } = useTableSelectionState({ data: rows, idKey: 'id', selectedKeys: selected, setSelectedKeys: setSelected });
  const selection = useTableSelection({ ...selectionConfig, getRowLabel: (d: Row) => deviceTitle(d) });
  const chosen = rows.filter((d) => selected.has(d.id));
  const pending = chosen.filter((d) => d.state === 'pending');
  const active = chosen.filter((d) => d.state === 'active');
  const disabled = chosen.filter((d) => d.state === 'disabled');
  const clear = () => setSelected(new Set());
  /** What could not be changed stays selected. */
  const keep = (left: DeviceInfo[]) => setSelected(new Set(left.map((d) => d.id)));
  const run = (request: BatchRequest) => batch.mutate(request, { onSuccess: (r) => keep(r.left) });
  const dialogFor = (kind: 'approve' | 'move' | 'revoke') => ({ devices: dialog?.kind === kind ? dialog.devices : [], onClose: () => setDialog(null), onDone: keep });
  const openFor = (kind: 'approve' | 'move' | 'revoke', devices: DeviceInfo[]) => {
    batch.reset(); // The report of the last action is not about this one.
    setDialog({ kind, devices });
  };

  if (isEmpty) {
    return (
      <EmptyState
        icon={<Laptop size={32} aria-hidden="true" />}
        title="No devices yet"
        description="Add a laptop, and it keeps the DNS and the filtering of this server at home and away."
        actions={<Button label="Add your first device" variant="primary" isDisabled={!!addReason} tooltip={addReason} onClick={onAdd} />}
      />
    );
  }

  const columns: TableColumn<Row>[] = [
    {
      key: 'name',
      header: 'Device',
      width: proportional(2.2, { minWidth: 176 }),
      renderCell: (d) => (
        <VStack gap={0.5}>
          <Link href={deviceHref(d)} weight="semibold" color="inherit">
            {deviceTitle(d)}
          </Link>
          {d.displayName && d.displayName !== d.name ? <Text type="supporting">{d.name}</Text> : null}
        </VStack>
      ),
    },
    { key: 'health', header: 'Protection', width: proportional(1.8, { minWidth: 144 }), renderCell: (d) => <DeviceHealthLabel device={d} /> },
    {
      key: 'group',
      header: 'Group',
      width: proportional(1, { minWidth: 80 }),
      renderCell: (d) => <Link href={objectHref('groups', d.group)}>{shortRef(d.group)}</Link>,
    },
    { key: 'owner', header: 'Owner', width: proportional(1, { minWidth: 80 }), renderCell: (d) => <Text color={d.owner ? 'primary' : 'secondary'}>{d.owner || '–'}</Text> },
    { key: 'seen', header: 'Last seen', width: proportional(1.2, { minWidth: 96 }), renderCell: (d) => <Text>{lastSeenText(d)}</Text> },
    { key: 'platform', header: 'System', width: proportional(1, { minWidth: 80 }), renderCell: (d) => <Text>{d.kind === 'profile' ? 'Profile' : platformLabel(d.platform)}</Text> },
  ];

  return (
    <VStack gap={3}>
      {state === 'pending' ? null : <WaitingDevicesNotice />}
      <HStack gap={2} vAlign="end" wrap="wrap">
        <TextField fieldWidth={300} label="Search devices" startIcon="search" placeholder="Name, owner or ID" value={search} onChange={(v) => setParams({ q: v || null })} hasClear />
        <SelectField label="State" width={200} value={state} options={STATE_OPTIONS} emptyLabel="All" onChange={(v) => setParams({ state: v || null })} />
        <ObjectRefPicker kind="clientgroups" label="Group" value={group ? [group] : []} emptyLabel="All groups" onChange={(v) => setParams({ group: v[0] ?? null })} />
        <StackItem size="fill" />
      </HStack>
      {chosen.length ? (
        <HStack gap={2} vAlign="center" wrap="wrap" role="toolbar" aria-label="Selected devices">
          <Text weight="semibold">{chosen.length} selected</Text>
          {pending.length ? <Button label="Approve" size="sm" variant="primary" isDisabled={!!(access.approve ?? access.batch)} tooltip={access.approve ?? access.batch} onClick={() => openFor('approve', pending)} /> : null}
          {active.length ? (
            <Button label="Disable" size="sm" variant="secondary" isDisabled={!!access.batch} tooltip={access.batch} isLoading={batch.isPending} onClick={() => run({ action: 'disable', devices: active, done: 'Disabled' })} />
          ) : null}
          {disabled.length ? (
            <Button label="Enable" size="sm" variant="secondary" isDisabled={!!access.batch} tooltip={access.batch} isLoading={batch.isPending} onClick={() => run({ action: 'enable', devices: disabled, done: 'Enabled' })} />
          ) : null}
          <Button label="Move" size="sm" variant="secondary" isDisabled={!!access.batch} tooltip={access.batch} onClick={() => openFor('move', chosen)} />
          <Button label="Revoke" size="sm" variant="destructive" isDisabled={!!(access.revoke ?? access.batch)} tooltip={access.revoke ?? access.batch} onClick={() => openFor('revoke', chosen)} />
          <Button label="Clear selection" size="sm" variant="ghost" onClick={clear} />
        </HStack>
      ) : null}
      <BatchReport result={batch.data} onDismiss={() => batch.reset()} />
      {missing.length ? (
        <Banner
          status="warning"
          title={`No answer from ${missing.map((n) => n.node).join(', ')}`}
          description="What these devices reported to that node is missing here, so some may be doing better or worse than shown."
          collapsible={false}
        />
      ) : null}
      {q.error ? <ErrorBanner error={q.error} /> : null}
      {q.isLoading ? <Loading /> : null}
      {q.data ? (
        <Card padding={2}>
          <Table<Row>
            aria-label="Devices"
            density="compact"
            hasHover
            idKey="id"
            data={rows}
            columns={columns}
            plugins={{ selection }}
            emptyState={<Text color="secondary">No device matches.</Text>}
          />
        </Card>
      ) : null}
      {q.hasNextPage ? (
        <HStack hAlign="center" vAlign="center" gap={3} wrap="wrap">
          <Text type="supporting" data-testid="devices-shown">
            These are the first {formatExact(rows.length)} devices. Selecting all rows selects only them.
          </Text>
          <Button label="Load more" variant="secondary" isLoading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()} />
        </HStack>
      ) : null}
      <Text type="supporting" as="p">
        Protection is what each device last said about itself. A laptop that is closed says nothing until it wakes up.
      </Text>
      <ApproveDialog {...dialogFor('approve')} />
      <MoveDialog {...dialogFor('move')} />
      <RevokeDialog {...dialogFor('revoke')} />
    </VStack>
  );
}
