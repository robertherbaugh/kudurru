// A native profile for a machine that cannot run the agent
// (dev-docs/device-agent.md 5.14): the weaker way, and labeled so. The answer
// holds a credential and is shown only here.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Text } from '@astryxdesign/core/Text';
import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { qk, useApi } from '../../api/context';
import { useDeviceSetup } from '../../api/devices';
import type { DeviceProfile, DeviceProfileRequest } from '../../api/types';
import { addressText, profileEndpoints } from '../../lib/devices';
import { CopyText } from '../CopyText';
import { ErrorBanner, Loading } from '../Feedback';
import { ObjectRefPicker } from '../fields/ObjectRefPicker';
import { SelectField } from '../fields/SelectField';
import { TextField } from '../fields/TextField';
import { FormDialog } from '../FormDialog';

const PLATFORMS = [
  { value: 'apple', label: 'iPhone, iPad or Mac', help: 'A file that you open on the device.' },
  { value: 'windows', label: 'Windows', help: 'Commands for a terminal as administrator.' },
];

/** Hands a file to the browser's download. */
function save(p: DeviceProfile): void {
  const bytes = Uint8Array.from(atob(p.contentBase64), (c) => c.charCodeAt(0));
  const url = URL.createObjectURL(new Blob([bytes], { type: p.contentType }));
  const a = document.createElement('a');
  a.href = url;
  a.download = p.filename;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ProfileDialog({ isOpen, onClose }: { isOpen: boolean; onClose: () => void }) {
  return isOpen ? <OpenDialog onClose={onClose} /> : null;
}

function OpenDialog({ onClose }: { onClose: () => void }) {
  const api = useApi();
  const qc = useQueryClient();
  const setup = useDeviceSetup({ refetchInterval: false });
  const usable = profileEndpoints(setup.data?.endpoints ?? []);
  const [displayName, setDisplayName] = useState('');
  const [platform, setPlatform] = useState('apple');
  const [endpoint, setEndpoint] = useState('');
  const [group, setGroup] = useState('');
  const [owner, setOwner] = useState('');
  const [showErrors, setShowErrors] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [made, setMade] = useState<DeviceProfile>();
  const chosen = endpoint || (usable[0]?.id ?? '');

  const submit = async () => {
    if (!displayName.trim()) {
      setShowErrors(true);
      return;
    }
    setBusy(true);
    setError(undefined);
    try {
      const body: DeviceProfileRequest = {
        displayName: displayName.trim(),
        platform: platform as DeviceProfileRequest['platform'],
        endpoint: chosen,
        ...(group ? { group } : {}),
        ...(owner.trim() ? { owner: owner.trim() } : {}),
      };
      setMade(await api.devices.createProfile(body));
      void qc.invalidateQueries({ queryKey: qk.devices('list') });
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  if (made) {
    return (
      <FormDialog isOpen onClose={onClose} title="The profile is ready" width={640} isDirty footer={<Button label="Done" variant="primary" onClick={onClose} />}>
        <Banner status="warning" title="This is shown only once" description="The profile holds the key of this one device. Delete the file after you have installed it. Revoke the device here if the file gets into other hands." collapsible={false} />
        {made.contentBase64 ? (
          <>
            <Text as="p">Send the file to the device and open it there, then allow it in the system settings under “Profile downloaded”.</Text>
            <Button label={`Download ${made.filename}`} variant="primary" onClick={() => save(made)} />
          </>
        ) : (
          <>
            <Text as="p">Run these commands in a terminal as administrator, then choose “Encrypted only” for this DNS server in the network settings.</Text>
            <CopyText text={made.instructions} name="Commands" label="Copy commands" variant="primary" />
            <CopyText text={made.template} name="DNS over HTTPS address" label="Copy address" />
          </>
        )}
      </FormDialog>
    );
  }

  const none = setup.data && usable.length === 0;
  return (
    <FormDialog
      isOpen
      onClose={onClose}
      title="Create a profile"
      subtitle="For a device that cannot run the agent"
      width={560}
      onSubmit={() => void submit()}
      noValidate
      footer={
        <>
          <Button label="Cancel" variant="ghost" onClick={onClose} />
          <Button type="submit" label="Create profile" variant="primary" isLoading={busy} isDisabled={!chosen} />
        </>
      }
    >
      <Banner
        status="warning"
        title="Weaker than the agent"
        description="The device never reports how it is doing. It has no DNS where this server cannot be reached, also on the sign-in page of a public Wi-Fi. Its key is part of an address that others on the device can read. Use the agent where you can."
        collapsible={false}
      />
      {setup.error ? <ErrorBanner error={setup.error} /> : null}
      {setup.isLoading ? <Loading /> : null}
      {none ? (
        <Banner
          status="info"
          title="No address for profiles"
          description="Devices accept a profile only for an address with a certificate of a public authority. Add one in Settings, under Devices, with trust “webpki”."
          collapsible={false}
        />
      ) : null}
      {setup.data && !none ? (
        <>
          <TextField label="Name of the device" value={displayName} onChange={setDisplayName} placeholder="Kiosk iPad" error={showErrors && !displayName.trim() ? 'Give the device a name' : undefined} />
          <SelectField label="System" value={platform} options={PLATFORMS} onChange={setPlatform} />
          {usable.length > 1 ? <SelectField label="Address" value={chosen} options={usable.map((e) => ({ value: e.id, label: addressText(e.dns, e.scope) }))} onChange={setEndpoint} /> : null}
          <ObjectRefPicker kind="clientgroups" label="Group" value={group ? [group] : []} onChange={(v) => setGroup(v[0] ?? '')} emptyLabel="Default group for devices" />
          <TextField label="Owner" value={owner} onChange={setOwner} isOptional />
        </>
      ) : null}
      {error ? <ErrorBanner error={error} title="The profile was not created" /> : null}
    </FormDialog>
  );
}
