// What to do with an enrollment link: install the agent, hand it the link, and
// watch the device arrive (dev-docs/device-agent.md 2.1). Shown by "Add a
// device" and by "Reconnect"; the link is on the screen only while they are open.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { CodeBlock } from '@astryxdesign/core/CodeBlock';
import { Collapsible } from '@astryxdesign/core/Collapsible';
import { Heading } from '@astryxdesign/core/Heading';
import { Link } from '@astryxdesign/core/Link';
import { SegmentedControl, SegmentedControlItem } from '@astryxdesign/core/SegmentedControl';
import { Spinner } from '@astryxdesign/core/Spinner';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { qk, useApi, useCan } from '../../api/context';
import { DEVICE_PAGE_MAX, useDeviceSetup } from '../../api/devices';
import type { DeviceCheckResult, DeviceEndpointSetting, DeviceInfo, DeviceTokenCreated } from '../../api/types';
import { addressText, AGENT_DOCS_URL, CHECKSUMS_FILE, deviceHref, deviceTitle, DOWNLOAD_URL, enrollingToken, INSTALLER_CHECKSUMS_FILE, installersSigned, tokenEnded } from '../../lib/devices';
import { formatDateTime } from '../../lib/format';
import { CopyText } from '../CopyText';
import { errorText } from '../Feedback';
import { QRCode } from '../QRCode';
import { DeviceHealthLabel } from './DeviceParts';

/** How often the link is read while the dialog waits for a laptop. */
const WAIT_POLL_MS = 2000;
/** How often the dialog asks whether a laptop came in from outside. */
const OUTSIDE_POLL_MS = 15_000;

type System = 'windows' | 'macos' | 'linux';

/** The system of this browser: the shortest way is to open the dashboard on the laptop itself. */
function thisSystem(): System {
  const p = `${navigator.platform} ${navigator.userAgent}`;
  if (/mac/i.test(p) && !/iphone|ipad/i.test(p)) return 'macos';
  return /win/i.test(p) ? 'windows' : 'linux';
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <VStack gap={2}>
      <Heading level={3}>
        {n}. {title}
      </Heading>
      {children}
    </VStack>
  );
}

/** What the server found when it tried its own addresses. */
export interface Reach {
  endpoints: DeviceEndpointSetting[];
  results: DeviceCheckResult[] | undefined;
  isChecking: boolean;
  /** Undefined without settings.write: this user cannot ask for the check. */
  check: (() => void) | undefined;
  /** The port of the devices listener. */
  port: string;
}

export interface LinkStepsProps {
  created: DeviceTokenCreated;
  /** Set when the link is for this existing device. */
  device?: DeviceInfo;
  reach: Reach;
  renewal: Renewal;
}

export function LinkSteps({ created, device, reach, renewal }: LinkStepsProps) {
  const [system, setSystem] = useState<System>(thisSystem);
  return (
    <VStack gap={5}>
      {/* First: with these no step on the laptop can work. */}
      <ReachReport reach={reach} only="problems" />
      <Step n={1} title="Install the agent on the laptop">
        <SegmentedControl label="System of the laptop" value={system} onChange={(v) => setSystem(v as System)}>
          <SegmentedControlItem value="linux" label="Linux" />
          <SegmentedControlItem value="windows" label="Windows (preview)" />
          <SegmentedControlItem value="macos" label="macOS (preview)" />
        </SegmentedControl>
        {system === 'linux' ? null : (
          <Banner
            status="warning"
            title="A preview that has not been tried on a laptop yet"
            description="Do not use it on a computer that you need every day. A defect in the agent can leave the computer without DNS until you remove the agent."
            endContent={
              <Link href={AGENT_DOCS_URL} isExternalLink>
                Read this first
              </Link>
            }
            collapsible={false}
          />
        )}
        <Text as="p">
          {device ? 'Skip this step if the kudurru agent is still on it. ' : ''}
          <Link href={DOWNLOAD_URL} isExternalLink>
            Download the agent
          </Link>
          {system === 'macos' ? ', unpack it, and run this command in the same folder.' : ' and install it.'} The easiest way is to open this page on the laptop itself.
        </Text>
        {system === 'macos' ? <CopyText text="sudo ./kudurru-agent install --preview" name="Installation command" label="Copy installation command" testId="device-install" /> : null}
        <Text type="supporting" as="p">
          {system === 'macos' ? 'macOS can refuse the program at first, because it is not signed yet. ' : ''}
          {system === 'windows' && !installersSigned(created.commands) ? 'Windows will warn about an unknown publisher, because the file is not signed yet. ' : ''}
          The file {system === 'windows' ? INSTALLER_CHECKSUMS_FILE : CHECKSUMS_FILE} on the download page shows whether a download is complete and unchanged.
        </Text>
      </Step>

      <Step n={2} title="Connect it">
        {system === 'linux' ? (
          <>
            <CopyText key="command" text={created.commands.linux} name="Command" label="Copy command" variant="primary" testId="device-command" />
            <Text as="p">Paste it into the Terminal app on the laptop and press Enter. It asks for the password of the laptop, shows the address of this server and asks once.</Text>
          </>
        ) : (
          <>
            <CopyText key="link" text={created.link} name="Link" label="Copy link" variant="primary" testId="device-link" />
            <Text as="p">
              Then open “Kudurru Agent” in the {system === 'windows' ? 'Start menu' : 'Applications folder'} and click “Connect to a server…”. It asks for administrator rights, finds the copied link by itself, shows the address of this server and asks once.
            </Text>
            {device ? (
              <Text as="p">If the window does not show this button, the laptop still has its old connection. Then use the {system === 'windows' ? 'PowerShell' : 'Terminal'} command under “Other ways to bring the link to the laptop”.</Text>
            ) : null}
          </>
        )}
        <Text type="supporting" as="p">
          {lifetime(created)} Keep it to yourself: whoever has it can add a device.
        </Text>
        <Collapsible trigger={<Text>Other ways to bring the link to the laptop</Text>} defaultIsOpen={false} chevronPosition="start">
          <VStack gap={4} paddingBlock={2}>
            {system === 'linux' ? <CopyText text={created.link} name="Link" label="Copy link" testId="device-link" /> : null}
            <VStack gap={1}>
              <Text weight="semibold">QR code</Text>
              <Text type="supporting" as="p">
                It holds the link. Scan it with a phone and send the link to the laptop.
              </Text>
              <QRCode text={created.link} label="QR code of the link" />
            </VStack>
            {system === 'macos' ? (
              <VStack gap={1}>
                <Text weight="semibold">Terminal</Text>
                <CopyText text={created.commands.macos} name="Command" label="Copy command" testId="device-command" />
              </VStack>
            ) : null}
            {system === 'windows' ? (
              <>
                <VStack gap={1}>
                  <Text weight="semibold">PowerShell as administrator</Text>
                  <CopyText text={created.commands.windows} name="PowerShell command" label="Copy PowerShell command" />
                </VStack>
                <VStack gap={1}>
                  <Text weight="semibold">Unattended installation</Text>
                  <Text type="supporting" as="p">
                    For device management. The link is part of this command, so programs on the computer can see it while the installer runs.
                  </Text>
                  <CopyText text={created.commands.msi} name="Installer command" label="Copy installer command" />
                </VStack>
              </>
            ) : null}
          </VStack>
        </Collapsible>
      </Step>

      <Step n={3} title="See it here">
        <Arrival key={created.id} created={created} device={device} renewal={renewal} />
        <ReachReport reach={reach} only="rest" />
        <OutsideProof reach={reach} />
        {created.warnings.map((w) => (
          <Warning key={w.key} id={w.key} message={w.message} />
        ))}
        <Text type="supporting" as="p">
          Laptops recognize this server by its data and its encryption key. Keep a backup of both; with a new key every laptop needs a new link.
        </Text>
      </Step>
    </VStack>
  );
}

function lifetime(t: DeviceTokenCreated): string {
  const uses = t.maxUses === 1 ? 'once' : t.maxUses === 0 ? 'for any number of devices' : `for ${t.maxUses} devices`;
  return `The link works ${uses}${t.expiresAt ? `, until ${formatDateTime(t.expiresAt)}` : ' and never expires'}.`;
}

function Warning({ id, message }: { id: string; message: string }) {
  // The wording of the home journey for the common case; the server's own for the others.
  if (id === 'no_public_endpoint') {
    return (
      <Text as="p" data-testid="device-lan-only">
        Away from home this laptop will use the local network&apos;s DNS without filtering.
      </Text>
    );
  }
  return <Banner status="warning" title={id === 'closed_without_public_endpoint' ? 'No DNS away from home' : 'Please note'} description={message} collapsible={false} />;
}

/** How long a new link may be missing from the list of links: a server with several nodes needs a moment. */
const LINK_GRACE_MS = 3000;
/** How often a list of more than one page is read again. */
const LONG_LIST_POLL_MS = 10_000;

/** The devices that a link enrolled, on whatever page of the list they are. */
async function enrolledWith(api: ReturnType<typeof useApi>, tokenID: string, uses: number): Promise<{ devices: DeviceInfo[]; pages: number }> {
  const devices: DeviceInfo[] = [];
  let next: string | undefined;
  let pages = 0;
  do {
    const page = await api.devices.list({ limit: DEVICE_PAGE_MAX, ...(next ? { continue: next } : {}) });
    devices.push(...page.items.filter((d) => enrollingToken(d) === tokenID));
    next = page.continue || undefined;
    pages++;
  } while (next && devices.length < uses);
  return { devices, pages };
}

/**
 * What became of a link. The link itself is asked first: it is one small list that says whether
 * somebody used it, also with thousands of devices, and whether it still works.
 */
function useArrival(created: DeviceTokenCreated, device: DeviceInfo | undefined, isReadable: boolean) {
  const api = useApi();
  const [start] = useState(Date.now);
  // The most uses that were read, once the link was found: from then on a missing one was deleted.
  const [used, setUsed] = useState<number>();
  const link = useQuery({
    queryKey: qk.devices('arrival', created.id, 'link'),
    queryFn: async () => ({ token: (await api.devices.tokens()).items.find((t) => t.id === created.id), readAt: Date.now() }),
    refetchInterval: (q) => (q.state.data?.token && tokenEnded(q.state.data.token) === 'Used' ? false : WAIT_POLL_MS),
    enabled: isReadable,
    gcTime: 0,
  });
  const token = link.data?.token;
  if (token && token.uses > (used ?? -1)) setUsed(token.uses);
  const gone = !!link.data && !token && (used !== undefined || link.data.readAt - start > LINK_GRACE_MS);
  // A link that is gone cannot say how often it was used at the end.
  const uses = gone ? Infinity : (used ?? 0);
  const list = useQuery({
    queryKey: qk.devices('arrival', created.id, 'devices', String(uses)),
    queryFn: async () => (device ? { devices: [await api.devices.get(device.id)], pages: 1 } : enrolledWith(api, created.id, uses)),
    placeholderData: (before) => before,
    refetchInterval: (q) => ((q.state.data?.pages ?? 0) > 1 ? LONG_LIST_POLL_MS : WAIT_POLL_MS),
    enabled: isReadable && uses > 0,
    gcTime: 0,
  });
  // A link for an existing device leaves its record as it is and replaces its credential.
  const known = new Set(device?.credentials.map((c) => c.id));
  const arrived = (list.data?.devices ?? []).filter((d) => !device || d.credentials.some((c) => !known.has(c.id)));
  // A new link cannot have expired: then the clock of this browser is wrong, and it says nothing about the end.
  const isClockRight = created.expiresAt === null || Date.parse(created.expiresAt) > start;
  const ended = gone ? 'deleted' : isClockRight && token && tokenEnded(token) === 'Expired' ? 'expired' : undefined;
  return { arrived, ended, isUsed: uses > 0, error: link.error ?? list.error } as const;
}

/** Another link in the place of one that ended. */
export interface Renewal {
  run: () => void;
  isBusy: boolean;
}

/** The devices that used the link, that it is still waiting, or that waiting is no use any more. */
function Arrival({ created, device, renewal }: { created: DeviceTokenCreated; device: DeviceInfo | undefined; renewal: Renewal }) {
  const qc = useQueryClient();
  const can = useCan();
  const readable = can('devices', 'read');
  const { arrived, ended, isUsed, error } = useArrival(created, device, readable);
  const count = arrived.length;
  const box = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!count) return;
    // The page behind the dialog shows the new device too.
    void qc.invalidateQueries({ queryKey: qk.devices('list') });
    // On a small screen the end of the dialog is out of sight.
    box.current?.scrollIntoView?.({ block: 'nearest' });
  }, [count, qc]);

  if (!readable) return <Text as="p">The device appears on the Devices page.</Text>;
  const isDone = count > 0 && created.maxUses === 1;
  return (
    <VStack ref={box} gap={2} role="status" aria-live="polite" data-testid="device-arrival">
      {arrived.map((d) => (
        <HStack key={d.id} gap={3} vAlign="center" wrap="wrap">
          <Text weight="semibold">{deviceTitle(d)}</Text>
          <DeviceHealthLabel device={d} />
          <Button label={`Open ${deviceTitle(d)}`} size="sm" variant="secondary" href={deviceHref(d)}>
            {d.state === 'pending' ? 'Review and approve' : 'Open'}
          </Button>
        </HStack>
      ))}
      {isDone ? null : ended ? (
        <Banner
          status="warning"
          title={ended === 'deleted' ? 'The link was deleted' : 'The link has expired'}
          description={count ? 'No other laptop can use it. Those that are here keep working.' : 'No laptop can use it any more.'}
          endContent={<Button label="Create a new link" size="sm" variant="secondary" isLoading={renewal.isBusy} onClick={renewal.run} />}
          collapsible={false}
        />
      ) : (
        <HStack gap={2} vAlign="center">
          <Spinner size="sm" aria-label="Waiting" />
          <Text>{count ? 'Waiting for more devices' : isUsed ? 'The link was used. The laptop appears here in a moment' : 'Waiting for the laptop'}</Text>
        </HStack>
      )}
      {error && !isDone ? <Text type="supporting">This server does not answer at the moment. This dialog keeps asking.</Text> : null}
    </VStack>
  );
}

/** Whether a laptop has come in from outside: the only proof that the way in works (2.1). */
function OutsideProof({ reach }: { reach: Reach }) {
  const setup = useDeviceSetup({ refetchInterval: OUTSIDE_POLL_MS });
  if (!setup.data || !reach.endpoints.some((e) => e.scope === 'public')) return null;
  const { lastSeen } = setup.data.outside;
  return (
    <Text as="p" data-testid="device-outside">
      Reached from outside: {lastSeen ? formatDateTime(lastSeen) : 'not yet. This changes when a laptop connects from another network.'}
    </Text>
  );
}

/** Only what needs the user: an address at home that does not answer, and an honest word about one outside. */
export function ReachReport({ reach, only }: { reach: Reach; /** Problems that stop every laptop, or everything else. */ only?: 'problems' | 'rest' }) {
  if (!reach.results) return null;
  return (
    <>
      {reach.results.map((r) => {
        const e = reach.endpoints.find((x) => x.id === r.id);
        const isProblem = r.result !== 'ok' && !r.inconclusive;
        if (!e || (only && isProblem !== (only === 'problems'))) return null;
        const address = addressText(e.dns, e.scope);
        const again = reach.check ? <Button label="Check again" size="sm" variant="secondary" isLoading={reach.isChecking} onClick={reach.check} /> : undefined;
        if (r.result === 'ok') {
          return e.scope === 'public' ? <Banner key={r.id} status="success" title={`This server answers at ${address}`} collapsible={false} /> : null;
        }
        if (r.inconclusive) {
          return <Banner key={r.id} status="info" title={`${address} could not be tested from here`} description={outsideHint(r)} endContent={again} collapsible={false} />;
        }
        if (r.result === 'unreachable') {
          return (
            <Banner key={r.id} status="warning" title={`This server does not answer at ${address}`} endContent={again} collapsible={false}>
              <VStack gap={2}>
                <Text as="p">Laptops cannot connect until it does. Check that the address is right. If kudurru runs in Docker, add this to the Compose file and start it again:</Text>
                <CodeBlock code={`ports:\n  - "${reach.port}:${reach.port}"`} language="yaml" width="100%" />
              </VStack>
            </Banner>
          );
        }
        return (
          <Banner
            key={r.id}
            status="error"
            title={r.result === 'wrong_server' ? `Another machine answers at ${address}` : `The certificate at ${address} is not the one of this server`}
            description={r.hint || (r.result === 'wrong_server' ? 'Laptops would refuse it. Check the address and, on your router, where the port forward leads.' : 'Something between the laptops and this server answers in its place.')}
            endContent={again}
            collapsible={false}
          />
        );
      })}
    </>
  );
}

function outsideHint(r: DeviceCheckResult): string {
  const how = r.hint || "Turn off Wi-Fi on the laptop and use a phone's hotspot. The agent reports the result.";
  return `Many routers cannot reach their own outside address from inside, so this does not mean that something is wrong. ${how}`;
}

/** The check of the saved or typed addresses, for a user who may ask for it. */
export function useReach(endpoints: DeviceEndpointSetting[], allowed: boolean, port: string): Reach & { error: string | undefined; reset: () => void } {
  const api = useApi();
  // The check that counts: an answer about an address that was changed meanwhile does not.
  const last = useRef(0);
  const [results, setResults] = useState<DeviceCheckResult[]>();
  const [isChecking, setChecking] = useState(false);
  const [error, setError] = useState<string>();
  const check = async () => {
    const mine = ++last.current;
    setChecking(true);
    setError(undefined);
    try {
      const { results: found } = await api.devices.check(endpoints);
      if (mine === last.current) setResults(found);
    } catch (err) {
      if (mine === last.current) setError(errorText(err));
    } finally {
      if (mine === last.current) setChecking(false);
    }
  };
  return {
    endpoints,
    results,
    isChecking,
    error,
    port,
    check: allowed && endpoints.length ? () => void check() : undefined,
    reset: () => {
      last.current++;
      setChecking(false);
      setResults(undefined);
      setError(undefined);
    },
  };
}
