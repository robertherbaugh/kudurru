// "Managed devices" on the page of a client group: how the agent behaves on the
// laptops of this group (dev-docs/device-agent.md 4.3), with the warnings that
// belong next to the settings (11.4, 11.6).
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Card } from '@astryxdesign/core/Card';
import { Collapsible } from '@astryxdesign/core/Collapsible';
import { Link } from '@astryxdesign/core/Link';
import { MetadataList, MetadataListItem } from '@astryxdesign/core/MetadataList';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useCan } from '../../api/context';
import { useDeviceSetup } from '../../api/devices';
import type { ClientGroup, DeviceTrustedNetwork, GroupDevices } from '../../api/types';
import { FAIL_MODES, groupDevicesBody, groupDevicesDraft, groupDevicesError, internalDomainError, maxPauseError, NOTICE_MAX, portalBypassError, PRIVATE_ZONES, trustedNetworkErrors, UPDATE_CHANNELS, type GroupDevicesDraft } from '../../lib/groupDevices';
import { parseDuration } from '../../lib/format';
import { EditableSection } from '../EditableSection';
import { DurationField, durationLabel, durationPresets } from '../fields/DurationField';
import { FieldGroup } from '../fields/FieldGroup';
import { SelectField } from '../fields/SelectField';
import { StringListField } from '../fields/StringListField';
import { SwitchField, TextAreaField, TextField } from '../fields/TextField';

const PORTAL_PRESETS = durationPresets(['0s', '2m', '5m', '10m', '30m'], 'Not allowed');
const PAUSE_PRESETS = durationPresets(['0s', '5m', '15m', '1h', '8h', '24h'], 'Not allowed');

function allowance(v: string): string {
  return parseDuration(v) === 0 ? 'Not allowed' : `Up to ${durationLabel(v)}`;
}

export interface GroupDevicesSectionProps {
  group: ClientGroup;
  groupRef: string;
  readOnlyReason: string;
  onSave: (devices: GroupDevices | undefined) => Promise<void>;
}

/** Shown once managed devices are on, or when the group already has settings for them. */
export function GroupDevicesSection({ group, groupRef, readOnlyReason, onSave }: GroupDevicesSectionProps) {
  const can = useCan();
  const setup = useDeviceSetup().data;
  if (!setup?.enabled && !group.spec.devices) return null;
  const ownHosts = (setup?.endpoints ?? []).flatMap((e) => (URL.canParse(e.dns) ? [new URL(e.dns).hostname.toLowerCase()] : []));
  const lacksPublic = !!setup?.enabled && !setup.endpoints.some((e) => e.scope === 'public');
  const value = groupDevicesDraft(group.spec.devices);
  return (
    <EditableSection<GroupDevicesDraft>
      title="Managed devices"
      description="How laptops and desktops with the kudurru agent behave while they are in this group. A change reaches them with their next contact."
      value={value}
      readOnlyReason={readOnlyReason}
      testId="section-devices"
      actions={
        can('devices', 'read') ? (
          <Link href={`/devices?group=${encodeURIComponent(groupRef)}`} hasUnderline>
            Devices of this group
          </Link>
        ) : undefined
      }
      view={<View value={value} lacksPublic={lacksPublic} />}
      edit={(d, set, showErrors) => <Form draft={d} onChange={set} showErrors={showErrors} ownHosts={ownHosts} lacksPublic={lacksPublic} />}
      validate={(d) => groupDevicesError(d, ownHosts)}
      onSave={(d) => onSave(groupDevicesBody(d))}
    />
  );
}

function ClosedWarning({ value, lacksPublic }: { value: GroupDevicesDraft; lacksPublic: boolean }) {
  if (value.failMode !== 'closed' || !lacksPublic) return null;
  return (
    <Banner
      status="warning"
      title="No DNS away from home"
      description="This group answers no names without this server, and this server has no address for devices that are away. Add one with “Add a device” on the Devices page."
      collapsible={false}
      data-testid="group-closed-warning"
    />
  );
}

function View({ value, lacksPublic }: { value: GroupDevicesDraft; lacksPublic: boolean }) {
  return (
    <VStack gap={3}>
      <MetadataList columns="multi">
        <MetadataListItem label="When this server is out of reach">{FAIL_MODES.find((m) => m.value === value.failMode)?.label}</MetadataListItem>
        {value.failMode === 'closed' ? <MetadataListItem label="Sign-in pages of a Wi-Fi">{allowance(value.portalBypass)}</MetadataListItem> : null}
        <MetadataListItem label="Pause by the user">{allowance(value.maxPause)}</MetadataListItem>
        <MetadataListItem label="Strict mode">{value.strict ? 'On' : 'Off'}</MetadataListItem>
        <MetadataListItem label="Code to stop or remove the agent">{value.protected ? 'Needed' : 'Not needed'}</MetadataListItem>
        <MetadataListItem label="Internal domains">{value.internalDomains.length ? value.internalDomains.join(', ') : 'None'}</MetadataListItem>
        <MetadataListItem label="Trusted networks">{value.trustedNetworks.length ? value.trustedNetworks.map((n) => n.name).join(', ') : 'None'}</MetadataListItem>
        <MetadataListItem label="Private zones">{PRIVATE_ZONES.find((m) => m.value === value.privateZones)?.label}</MetadataListItem>
        {value.notice ? <MetadataListItem label="Notice">{value.notice}</MetadataListItem> : null}
      </MetadataList>
      <ClosedWarning value={value} lacksPublic={lacksPublic} />
    </VStack>
  );
}

interface FormProps {
  draft: GroupDevicesDraft;
  onChange: (d: GroupDevicesDraft) => void;
  showErrors: boolean;
  ownHosts: string[];
  lacksPublic: boolean;
}

function Form({ draft, onChange, showErrors, ownHosts, lacksPublic }: FormProps) {
  const set = (patch: Partial<GroupDevicesDraft>) => onChange({ ...draft, ...patch });
  return (
    <VStack gap={5}>
      <SelectField label="When this server is out of reach" value={draft.failMode} options={FAIL_MODES} onChange={(v) => set({ failMode: v as GroupDevicesDraft['failMode'] })} />
      <ClosedWarning value={draft} lacksPublic={lacksPublic} />
      {draft.failMode === 'closed' ? (
        <DurationField
          label="Sign-in pages of a Wi-Fi"
          value={draft.portalBypass}
          onChange={(portalBypass) => set({ portalBypass })}
          presets={PORTAL_PRESETS}
          error={portalBypassError(draft.portalBypass) ?? undefined}
          description="How long the DNS of the network may be used so that a sign-in page can open, at most three times per network in 24 hours. A network can fake such a page to gain this time; every use is reported."
        />
      ) : null}
      <DurationField
        label="Longest pause"
        value={draft.maxPause}
        onChange={(maxPause) => set({ maxPause })}
        presets={PAUSE_PRESETS}
        error={maxPauseError(draft.maxPause) ?? undefined}
        description="How long somebody at the device may pause the agent."
      />
      <SwitchField label="Strict mode" value={draft.strict} onChange={(strict) => set({ strict })} help="The agent blocks other DNS servers that programs on the device try to use directly." />
      <SwitchField label="Ask for a code" value={draft.protected} onChange={(v) => set({ protected: v })} help="Stopping, pausing or removing the agent needs the removal code from the page of the device. It guards against curiosity, not against an administrator of the laptop." />
      <StringListField
        label="Internal domains"
        value={draft.internalDomains}
        onChange={(internalDomains) => set({ internalDomains })}
        placeholder="corp.example"
        itemError={internalDomainError}
        addLabel="Add domain"
        description="Names below these domains are asked of the VPN, or of the network the device is in. List only names that are useless without the VPN or the office network: in a foreign network, its DNS server sees them."
      />
      <FieldGroup label="Trusted networks">
        <VStack gap={3}>
          <Text type="supporting" as="p">
            In a trusted network the device uses the DNS of that network, for example in an office that is already filtered. It recognizes the network by a host that presents a known key.
          </Text>
          <Banner
            status="info"
            title="The host must answer only inside the network"
            description="If it can be reached from the Internet, any network can pass for the trusted one, and devices there are not filtered."
            collapsible={false}
          />
          {draft.trustedNetworks.map((n, i) => (
            <NetworkCard
              key={i}
              n={i + 1}
              value={n}
              showErrors={showErrors}
              ownHosts={ownHosts}
              onChange={(next) => set({ trustedNetworks: draft.trustedNetworks.map((x, j) => (j === i ? next : x)) })}
              onRemove={() => set({ trustedNetworks: draft.trustedNetworks.filter((_, j) => j !== i) })}
            />
          ))}
          <HStack>
            <Button label="Add trusted network" size="sm" variant="secondary" onClick={() => set({ trustedNetworks: [...draft.trustedNetworks, { name: '', url: 'https://', spki: '' }] })} />
          </HStack>
        </VStack>
      </FieldGroup>
      <SelectField label="Private zones" value={draft.privateZones} options={PRIVATE_ZONES} onChange={(v) => set({ privateZones: v as GroupDevicesDraft['privateZones'] })} />
      <TextAreaField
        label="Notice"
        value={draft.notice}
        onChange={(notice) => set({ notice })}
        rows={3}
        maxLength={NOTICE_MAX}
        isOptional
        help="The agent shows this text beside what this server records, for example who to ask."
      />
      <Collapsible trigger={<Text>Updates</Text>} defaultIsOpen={false} chevronPosition="start">
        <SelectField label="Update channel" value={draft.updateChannel} options={UPDATE_CHANNELS} onChange={(updateChannel) => set({ updateChannel })} help="Stored for a later version. It has no effect yet." />
      </Collapsible>
    </VStack>
  );
}

function NetworkCard({ n, value, onChange, onRemove, showErrors, ownHosts }: { n: number; value: DeviceTrustedNetwork; onChange: (v: DeviceTrustedNetwork) => void; onRemove: () => void; showErrors: boolean; ownHosts: string[] }) {
  const errors = trustedNetworkErrors(value, ownHosts);
  const shown = (field: keyof DeviceTrustedNetwork) => (showErrors || (value[field] !== '' && value[field] !== 'https://') ? errors[field] : undefined);
  return (
    <Card padding={3} role="group" aria-label={`Trusted network ${n}`}>
      <VStack gap={3}>
        <TextField label="Name" value={value.name} onChange={(name) => onChange({ ...value, name })} placeholder="Head office" error={shown('name')} help="The person at the device sees it." />
        <TextField label="Address of a host inside" value={value.url} onChange={(url) => onChange({ ...value, url })} placeholder="https://intranet.corp.example" mono error={shown('url')} />
        <TextField label="Pin of its key" value={value.spki} onChange={(spki) => onChange({ ...value, spki })} placeholder="sha256/…=" mono error={shown('spki')} help="The SHA-256 of the public key of its certificate, in base64." />
        <HStack>
          <Button label={`Remove trusted network ${n}`} size="sm" variant="ghost" onClick={onRemove}>
            Remove
          </Button>
        </HStack>
      </VStack>
    </Card>
  );
}
