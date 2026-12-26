// Confirming a computer that shows a code (/devices/activate,
// dev-docs/device-agent.md 5.9.2): the person signs in, types the code, compares
// what waits with the computer in front of him, and confirms. The code is never
// taken from the address of the page, because somebody else could send a link
// that way; the page always asks for it.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { MetadataList, MetadataListItem } from '@astryxdesign/core/MetadataList';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { ApiError } from '../api/client';
import { canAnyScope, qk, useApi, useCan, usePrimaryOnly, useSession, useStaticMode } from '../api/context';
import type { DeviceActivation, DeviceInfo } from '../api/types';
import { errorText } from '../components/Feedback';
import { TextField } from '../components/fields/TextField';
import { Page, PageHeader, Panel } from '../components/layout/Page';
import { deviceTitle, platformLabel } from '../lib/devices';
import { formatDateTime, formatTime } from '../lib/format';

const formAttrs: object = { noValidate: true };

/** The focus moves to these parts only to be read from there; they are no control that needs a ring. */
const NO_RING = { outline: 'none' };

/** The refusals in words for the person at the computer. */
function activationError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 404) return 'No computer waits with this code. Check the letters; a code works for ten minutes. If it is older, start again on the computer.';
    if (err.status === 429) return 'Too many tries. Wait a minute, then try again.';
    if (err.status === 402) return 'This server cannot take another device now. Ask the administrator.';
  }
  return errorText(err);
}

export default function DeviceActivatePage() {
  const api = useApi();
  const qc = useQueryClient();
  const can = useCan();
  const { data: me } = useSession();
  const primaryOnly = usePrimaryOnly();
  const isStatic = useStaticMode();
  const [code, setCode] = useState('');
  const [found, setFound] = useState<DeviceActivation>();
  const [done, setDone] = useState<DeviceInfo>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  // Each step replaces the last one with the control that had the focus. Without a new place a
  // keyboard starts again at the top of the page, and a screen reader says nothing.
  const step = useRef<HTMLElement>(null);
  useEffect(() => {
    if (found || done) step.current?.focus();
  }, [found, done]);
  const why = !me || !canAnyScope(me, 'devices', 'own') ? 'Needs devices.own' : isStatic ? 'Read-only in static mode' : primaryOnly('activateDevice');

  const run = async (step: () => Promise<void>) => {
    setBusy(true);
    setError(undefined);
    try {
      await step();
    } catch (err) {
      setError(activationError(err));
      setFound(undefined);
    } finally {
      setBusy(false);
    }
  };
  const lookup = () => {
    if (code.replace(/[^A-Za-z0-9]/g, '').length < 8) {
      setError('The code has eight letters and digits, such as 7QKM-2XPA.');
      return;
    }
    void run(async () => setFound(await api.devices.lookupActivation(code.trim())));
  };
  const confirm = () =>
    void run(async () => {
      setDone(await api.devices.activate(code.trim()));
      void qc.invalidateQueries({ queryKey: qk.devices() });
    });

  const back = { href: can('devices', 'read') ? '/devices?tab=mine' : '/devices', label: 'Devices' };
  if (done) {
    const waits = done.state === 'pending';
    return (
      <Page maxWidth={640}>
        <PageHeader title="Add this computer" back={back} />
        <VStack ref={step} tabIndex={-1} style={NO_RING} data-testid="activate-done">
          <Banner
            status={waits ? 'info' : 'success'}
            title={waits ? `${deviceTitle(done)} waits for approval` : `${deviceTitle(done)} is connected`}
            description={waits ? 'The code is right. An administrator still has to approve the computer; then it connects by itself.' : 'You can close this page. The computer now uses the DNS of this server.'}
            collapsible={false}
          />
        </VStack>
      </Page>
    );
  }

  return (
    <Page maxWidth={640}>
      <PageHeader title="Add this computer" back={back} description="For a computer whose kudurru agent shows a code." />
      {why ? <Banner status="warning" title="Not possible here" description={`${why}.`} collapsible={false} /> : null}
      <Panel title={found ? 'Is this the computer?' : 'Enter the code'} headingId="activate-title">
        {found ? (
          <VStack gap={4} ref={step} tabIndex={-1} role="group" aria-labelledby="activate-title" style={NO_RING}>
            <MetadataList columns="multi">
              <MetadataListItem label="Name">{found.hostname || '–'}</MetadataListItem>
              <MetadataListItem label="System">{platformLabel(found.platform)}</MetadataListItem>
              <MetadataListItem label="Address">{found.address || '–'}</MetadataListItem>
              <MetadataListItem label="Asked at">{formatDateTime(found.createdAt)}</MetadataListItem>
            </MetadataList>
            <Text as="p" weight="semibold">
              Confirm only a computer that is in front of you.
            </Text>
            <Text type="supporting" as="p">
              It becomes one of your devices, and what it looks up counts as yours. The code works until {formatTime(found.expiresAt)}.
            </Text>
            <HStack gap={2} wrap="wrap">
              <Button label="Yes, add this computer" variant="primary" isLoading={busy} isDisabled={!!why} tooltip={why} onClick={confirm} />
              <Button
                label="No"
                variant="ghost"
                onClick={() => {
                  setFound(undefined);
                  setCode('');
                }}
              />
            </HStack>
          </VStack>
        ) : (
          <VStack
            as="form"
            gap={3}
            {...formAttrs}
            onSubmit={(e: FormEvent) => {
              e.preventDefault();
              lookup();
            }}
          >
            <TextField
              label="Code"
              value={code}
              onChange={(v) => {
                setCode(v);
                setError(undefined);
              }}
              placeholder="XXXX-XXXX"
              mono
              fieldWidth={240}
              hasAutoFocus
              autoComplete="one-time-code"
              hasSpellCheck={false}
              isDisabled={!!why}
              error={error}
              help="Capital or small letters, with or without the hyphen."
            />
            <HStack>
              <Button type="submit" label="Continue" variant="primary" isLoading={busy} isDisabled={!!why} />
            </HStack>
          </VStack>
        )}
      </Panel>
    </Page>
  );
}
