// "Add a device" (dev-docs/device-agent.md 2.1): one question that is already
// answered, one optional question, one button. The button turns managed devices
// on when they are off, saves the address and makes the link; the same dialog
// then says what to do on the laptop and shows it arrive. Everything a company
// needs on top is in the advanced section.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Collapsible } from '@astryxdesign/core/Collapsible';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { qk, useApi, useCannotReason } from '../../api/context';
import { useDeviceSetup } from '../../api/devices';
import type { DeviceSetup, DeviceTokenCreated, DeviceTokenRequest } from '../../api/types';
import { addressDraft, addressError, addressText, hasOwnAddresses, isBareAddress, listenerPort, mergeEndpoints, newEndpoints, type AddressDraft } from '../../lib/devices';
import { ErrorBanner, errorText, Loading } from '../Feedback';
import { NumberField, numberError } from '../fields/NumberField';
import { ObjectRefPicker } from '../fields/ObjectRefPicker';
import { SelectField } from '../fields/SelectField';
import { SwitchField, TextField } from '../fields/TextField';
import { FormDialog } from '../FormDialog';
import { LinkSteps, ReachReport, useReach } from './LinkSteps';

/** How long to wait for the listener after devices were turned on. */
const LISTENER_WAIT_MS = 10_000;
const LISTENER_POLL_MS = 400;

const EXPIRY = [
  { value: '1h', label: '1 hour' },
  { value: '24h', label: '1 day' },
  { value: '168h', label: '7 days' },
  { value: '720h', label: '30 days' },
  { value: '2160h', label: '90 days' },
  { value: 'never', label: 'Never', help: 'Delete the link on the Devices page when it is no longer needed.' },
];

interface Advanced {
  description: string;
  group: string;
  owner: string;
  uses: string;
  expiresIn: string;
  requireApproval: boolean;
  replaceSameMachine: boolean;
}

const DEFAULTS: Advanced = { description: '', group: '', owner: '', uses: '1', expiresIn: '1h', requireApproval: false, replaceSameMachine: false };

/** POST /devices/tokens: only what somebody changed, so that the server's defaults apply. */
function tokenRequest(a: Advanced): DeviceTokenRequest {
  const maxUses = Number(a.uses);
  return {
    ...(a.description.trim() ? { description: a.description.trim() } : {}),
    ...(a.group ? { group: a.group } : {}),
    ...(a.owner.trim() ? { owner: a.owner.trim() } : {}),
    ...(maxUses !== 1 || a.expiresIn === 'never' ? { maxUses } : {}),
    ...(a.expiresIn !== '1h' ? { expiresIn: a.expiresIn } : {}),
    ...(a.requireApproval ? { requireApproval: true } : {}),
    ...(maxUses !== 1 && a.replaceSameMachine ? { replaceSameMachine: true } : {}),
  };
}

export interface AddDeviceDialogProps {
  isOpen: boolean;
  onClose: () => void;
  /** Opens with the advanced section, for a link that many machines use. */
  isAdvanced?: boolean;
}

export function AddDeviceDialog({ isOpen, onClose, isAdvanced }: AddDeviceDialogProps) {
  // The content mounts with each opening, so a closed dialog forgets the link.
  return isOpen ? <OpenDialog onClose={onClose} isAdvanced={isAdvanced} /> : null;
}

function OpenDialog({ onClose, isAdvanced }: { onClose: () => void; isAdvanced: boolean | undefined }) {
  const setup = useDeviceSetup({ refetchInterval: false });
  if (!setup.data) {
    return (
      <FormDialog isOpen onClose={onClose} title="Add a device" footer={<Button label="Close" variant="secondary" onClick={onClose} />}>
        {setup.error ? <ErrorBanner error={setup.error} /> : <Loading />}
      </FormDialog>
    );
  }
  return <AddForm setup={setup.data} onClose={onClose} isAdvanced={isAdvanced} />;
}

function AddForm({ setup: opened, onClose, isAdvanced }: { setup: DeviceSetup; onClose: () => void; isAdvanced: boolean | undefined }) {
  const api = useApi();
  const qc = useQueryClient();
  const cannot = useCannotReason();
  // What the server said last; the fields keep what they had when the dialog opened.
  const [setup, setSetup] = useState(opened);
  const [address, setAddress] = useState<AddressDraft>(() => addressDraft(opened));
  const [more, setMore] = useState<Advanced>(DEFAULTS);
  const [showErrors, setShowErrors] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ title: string; text: string }>();
  const [notKept, setNotKept] = useState(false);
  const [created, setCreated] = useState<DeviceTokenCreated>();

  const noSettings = cannot('settings', 'write');
  const own = hasOwnAddresses(setup);
  const port = listenerPort(setup);
  const added = own ? [] : newEndpoints(setup.endpoints, address, port);
  const all = own ? setup.endpoints : mergeEndpoints(setup.endpoints, added);
  const reach = useReach(all, !noSettings, port);

  const homeError = addressError(address.home, 'lan') ?? (all.length === 0 ? 'The name or address of this server in your network' : null);
  const awayError = addressError(address.away, 'public');
  const usesError = numberError(more.uses, { min: 0, max: 100_000 });
  // Without the right to change settings somebody else has to do the first step.
  const blocked = noSettings && (!setup.enabled || setup.endpoints.length === 0) ? `Managed devices are not set up yet, and you cannot change settings (${noSettings}). Ask an administrator to add the first device.` : undefined;

  const change = (patch: Partial<AddressDraft>) => {
    setAddress({ ...address, ...patch });
    reach.reset();
  };

  /** Turns devices on and saves the addresses in one write, then waits for the listener. */
  const prepare = async (): Promise<boolean> => {
    // What another administrator saved since the dialog opened stays.
    let now = await api.devices.setup();
    const missing = own ? [] : newEndpoints(now.endpoints, address, port);
    if (!now.listener.address && missing.some((e) => e.scope === 'lan')) {
      // Laptops at home come to the devices listener, and this server has none. Before anything is saved.
      setError({
        title: 'This server does not listen for laptops',
        text: 'The setting listeners.devices.address is empty. Set it to 0.0.0.0:8443 in the configuration file of the server, start the server again, then come back here.',
      });
      return false;
    }
    if (!noSettings && (!now.enabled || missing.length || !now.instanceSaved)) {
      const saved = await api.settings.patch({
        devices: {
          ...(now.enabled ? {} : { enabled: true }),
          ...(missing.length ? { endpoints: mergeEndpoints(now.endpoints, missing) } : {}),
          // Fixes the identity that laptops remember, so that they find the server again after a move.
          ...(now.instanceSaved ? {} : { instance: now.instance }),
        },
      });
      setNotKept(saved.persisted === false);
      const until = Date.now() + LISTENER_WAIT_MS;
      do {
        now = await api.devices.setup();
        if (now.listener.state !== 'off' || !now.listener.address) break;
        await new Promise((resolve) => setTimeout(resolve, LISTENER_POLL_MS));
      } while (Date.now() < until);
    }
    setSetup(now);
    qc.setQueryData(qk.devices('setup'), now);
    void qc.invalidateQueries({ queryKey: qk.settings });
    const { address: at, error: reason } = now.listener;
    if (now.listener.state === 'failed') {
      const busy = /in use/i.test(reason) ? ` Another program uses ${at}. Stop it, or choose another port with listeners.devices.address, then try again.` : ' Check listeners.devices.address, then try again.';
      setError({ title: 'This server cannot listen for laptops', text: `${reason}.${busy}` });
      return false;
    }
    return true;
  };

  const submit = async () => {
    if (homeError || awayError || usesError) {
      setShowErrors(true);
      return;
    }
    setBusy(true);
    setError(undefined);
    try {
      if (!(await prepare())) return;
      setCreated(await api.devices.createToken(tokenRequest(more)));
      reach.check?.();
      void qc.invalidateQueries({ queryKey: qk.devices('tokens') });
    } catch (err) {
      setError({ title: 'The link could not be created', text: errorText(err) });
    } finally {
      setBusy(false);
    }
  };

  if (created) {
    return (
      <FormDialog isOpen onClose={onClose} title="Add a device" subtitle="Three steps on the laptop" width={680} isDirty footer={<Button label="Done" variant="primary" onClick={onClose} />}>
        {notKept ? (
          <Banner status="warning" title="This setting is lost at the next restart" description="The server has no file for its settings. Set devices.enabled, devices.instance and devices.endpoints in its configuration too." collapsible={false} />
        ) : null}
        {error ? <Banner status="error" title={error.title} description={error.text} collapsible={false} /> : null}
        <LinkSteps created={created} reach={reach} renewal={{ run: () => void submit(), isBusy: busy }} />
      </FormDialog>
    );
  }

  const set = (patch: Partial<Advanced>) => setMore({ ...more, ...patch });
  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title="Add a device"
      subtitle="A laptop or desktop that keeps the DNS of this server wherever it is"
      width={680}
      onSubmit={() => void submit()}
      noValidate
      footer={
        <>
          <Button label="Cancel" variant="ghost" onClick={onClose} />
          <Button type="submit" label="Create link" variant="primary" isLoading={busy} isDisabled={!!blocked} tooltip={blocked} />
        </>
      }
    >
      {blocked ? <Banner status="info" title="An administrator has to start" description={blocked} collapsible={false} /> : null}
      {error ? <Banner status="error" title={error.title} description={error.text} collapsible={false} /> : null}
      {own ? (
        <Text as="p">
          Laptops reach this server at {setup.endpoints.map((e) => addressText(e.dns, e.scope)).join(', ')}. An administrator set these addresses in Settings, under Devices.
        </Text>
      ) : (
        <VStack gap={4}>
          <TextField
            label="Address of this server in your network"
            value={address.home}
            onChange={(home) => change({ home })}
            mono
            autoComplete="off"
            hasSpellCheck={false}
            isDisabled={!!noSettings}
            disabledMessage={noSettings}
            error={address.home || showErrors ? (homeError ?? undefined) : undefined}
            help={
              setup.endpoints.length
                ? 'If the address of this server changes, enter the new one here. Laptops keep the old one until they have been at home once.'
                : 'Already filled in. Change it only if it is wrong. The server should keep this address.'
            }
          />
          <VStack gap={2}>
            <HStack gap={2} vAlign="end" wrap="wrap">
              <TextField
                fieldWidth={440}
                label="Name or address of this server from outside"
                isOptional
                value={address.away}
                onChange={(away) => change({ away })}
                placeholder="dns.home.example"
                mono
                autoComplete="off"
                hasSpellCheck={false}
                isDisabled={!!noSettings}
                disabledMessage={noSettings}
                error={address.away ? (awayError ?? undefined) : undefined}
              />
              {/* Nothing answers before devices are on; after the button below the check runs by itself. */}
              {setup.enabled && address.away.trim() && !awayError ? (
                <Button label="Check" variant="secondary" isLoading={reach.isChecking} isDisabled={!reach.check} tooltip={noSettings} onClick={() => reach.check?.()} />
              ) : null}
            </HStack>
            {address.away.trim() ? (
              <Text type="supporting" as="p">
                On your router, forward port 443 to port {port} of this server. If something else already uses port 443, forward port 8443 and add “:8443” to the name here.
              </Text>
            ) : (
              <Text type="supporting" as="p" data-testid="device-away-empty">
                You can leave this empty. Away from home this laptop will use the local network&apos;s DNS without filtering.
              </Text>
            )}
            {isBareAddress(address.away) && !awayError ? (
              <Text as="p" data-testid="device-bare-address">
                This address can change. A dynamic DNS name, which many routers offer, keeps working.
              </Text>
            ) : null}
            {reach.error ? <Banner status="error" title="The check did not run" description={reach.error} collapsible={false} /> : null}
            <ReachReport reach={reach} />
          </VStack>
        </VStack>
      )}
      <Collapsible trigger={<Text>Advanced</Text>} defaultIsOpen={isAdvanced ?? false} chevronPosition="start">
        <VStack gap={4} paddingBlock={2}>
          <TextField label="Description" value={more.description} onChange={(description) => set({ description })} isOptional htmlName="link-description" help="Shown in the list of links." />
          <ObjectRefPicker kind="clientgroups" label="Group" value={more.group ? [more.group] : []} onChange={(v) => set({ group: v[0] ?? '' })} emptyLabel="Default group for devices" description="Its policies apply to the device." />
          <TextField label="Owner" value={more.owner} onChange={(owner) => set({ owner })} isOptional help="A user name or any text. A person who signs in under this name can see and remove the device." />
          <NumberField label="Number of devices" value={more.uses} onChange={(uses) => set({ uses })} min={0} max={100_000} help="How often the link can be used. 0 means any number." error={showErrors ? (usesError ?? undefined) : undefined} />
          <SelectField label="The link works for" value={more.expiresIn} options={EXPIRY} onChange={(expiresIn) => set({ expiresIn })} />
          <SwitchField label="Wait for approval" value={more.requireApproval} onChange={(requireApproval) => set({ requireApproval })} help="A new device gets no DNS from this server until somebody approves it here." />
          {more.uses.trim() !== '1' ? (
            <SwitchField label="Replace the same machine" value={more.replaceSameMachine} onChange={(replaceSameMachine) => set({ replaceSameMachine })} help="When a reinstalled computer uses the link again, its old record is removed." />
          ) : null}
        </VStack>
      </Collapsible>
    </FormDialog>
  );
}
