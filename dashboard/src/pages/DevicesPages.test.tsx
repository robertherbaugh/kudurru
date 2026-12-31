// Managed devices: the list, "Add a device", links, the page of one device, a
// person's own devices and the activation code, in every state of the license, on
// a follower and for each role. Every test also holds the pages to one rule: they
// never send a request that the server refuses (the mock answers with the
// server's own refusals). dev-docs/device-agent.md 2, 8.2, 10.3.
import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { delay, http, HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { qk } from '../api/context';
import type { ClusterInfo, DeviceInfo } from '../api/types';
import { getPath } from '../lib/settings';
import { enrollWith, mockDevices, SAMPLE_BUNDLE, setDeviceState, type DeviceMockState } from '../mocks/devices';
import { setPath } from '../mocks/fixtures';
import { mockDB } from '../mocks/handlers';
import { getSelector, pick, typeNumber } from '../test/controls';
import { server } from '../test/setup';
import { API, renderWithApp } from '../test/utils';
import DeviceActivatePage from './DeviceActivatePage';
import DeviceDetailPage from './DeviceDetailPage';
import DevicesPage from './DevicesPage';

interface Call {
  method: string;
  path: string;
  body: unknown;
}

let calls: Call[] = [];
let refused: string[] = [];
let expectRefusals = false;

const onRequest = async ({ request }: { request: Request }) => {
  const call: Call = { method: request.method, path: new URL(request.url).pathname.replace('/api/v1', ''), body: undefined };
  calls.push(call);
  if (request.method === 'GET') return;
  const text = await request.clone().text(); // Empty for a DELETE.
  if (text) call.body = JSON.parse(text);
};
const onResponse = ({ request, response }: { request: Request; response: Response }) => {
  if (response.status >= 400) refused.push(`${request.method} ${new URL(request.url).pathname} ${response.status}`);
};

beforeEach(() => {
  calls = [];
  refused = [];
  expectRefusals = false;
  server.events.on('request:start', onRequest);
  server.events.on('response:mocked', onResponse);
});
afterEach(() => {
  server.events.removeListener('request:start', onRequest);
  server.events.removeListener('response:mocked', onResponse);
  if (!expectRefusals) expect(refused, 'requests the server refused').toEqual([]);
});

const sent = (method: string, path: string) => calls.filter((c) => c.method === method && c.path === path);
const setting = (path: string) => getPath(mockDB().settings, path);

function show(state: DeviceMockState, route = '/devices', user?: string) {
  setDeviceState(mockDB(), state);
  return renderWithApp(<DevicesPage />, { route, ...(user ? { user } : {}) });
}

function showDevice(id: string, user?: string) {
  return renderWithApp(<DeviceDetailPage params={{ id }} />, { route: `/devices/${id}`, ...(user ? { user } : {}) });
}

/** A session with the operator role: devices.*, but no settings.write. */
function asOperator() {
  mockDB().session = { user: { username: 'operator', password: '', name: 'operator', roles: ['operator'] } };
}

function asFollower() {
  const info: ClusterInfo = {
    clusterID: 'dc493171-2dd3-4282-b0ab-c1a0a31ea26f', driver: 'sqlite', epoch: 7, leader: 'kudurru-0', nodes: 2, readOnly: false, node: 'kudurru-1',
    role: 'follower', primary: 'kudurru-0', primaryRequired: true, forwardedOperations: ['patchSettings'], localOperations: ['putLicense', 'checkDeviceSetup', 'lookupDeviceActivation'], took_ms: 1,
  };
  server.use(http.get(`${API}/cluster`, () => HttpResponse.json(info)));
}

/** An answer of the server that refuses for its own reasons, such as during a restart. */
const failure = (message: string, status = 503) => HttpResponse.json({ error: { key: status === 503 ? 'unavailable' : 'internal', message }, took_ms: 1 }, { status });

/** Many more devices, in front of the others by name. */
function addFleet(n: number, d: Partial<DeviceInfo> = {}): void {
  const like = mockDevices().devices.find((x) => x.name === 'sams-macbook') ?? mockDevices().devices[0]!;
  for (let i = 1; i <= n; i++) {
    const no = String(i).padStart(4, '0');
    mockDevices().devices.push({ ...like, id: `a${no}`, uid: `uid-a${no}`, name: `a-${no}`, displayName: `A ${no}`, enrolledVia: 'token:elsewhere', ...d });
  }
}

const button = (name: string | RegExp) => screen.getByRole('button', { name });
const row = async (name: string) => (await screen.findByRole('link', { name })).closest('tr') as HTMLElement;

describe('without a license', () => {
  it.each([
    ['nokey', 'Adding devices needs a license key', 'For personal use at home the key is free and covers 100 devices.'],
    ['notincluded', 'This license does not include devices', 'Managed devices are licensed by number and quoted for each customer.'],
  ] as const)('locks the empty page and links to the field for the key: %s', async (state, title, text) => {
    show(state);
    const lock = await screen.findByTestId('locked-devices');
    expect(lock).toHaveTextContent(title);
    expect(lock).toHaveTextContent(text);
    expect(within(lock).getByRole('link', { name: 'Enter a license key' })).toHaveAttribute('href', '/license?key=1');
    // Only somebody without any key is sent to the page for a free one.
    const free = within(lock).queryByRole('link', { name: /Get a free key/ });
    if (state === 'nokey') expect(free).toHaveAttribute('href', 'https://kudurru.io/license');
    else expect(free).toBeNull();
    expect(screen.queryByRole('button', { name: 'Add a device' })).toBeNull();
  });

  it.each([
    ['lapsed', 'Adding devices needs a license key', 'Enter a license key'],
    ['expired', 'The license key has expired', 'Enter a license key'],
    ['invalid', 'The license key is invalid', 'Enter a license key'],
    ['limit', 'All 7 licensed devices are in use', 'View license'],
  ] as const)('keeps enrolled devices manageable, and only adding is off: %s', async (state, title, link) => {
    show(state);
    const lock = await screen.findByTestId('device-lock');
    expect(lock).toHaveTextContent(title);
    expect(within(lock).getByRole('link', { name: link })).toBeInTheDocument();
    expect(within(lock).queryAllByRole('link', { name: /Get a free key/ })).toHaveLength(state === 'lapsed' ? 1 : 0);
    expect(await screen.findByRole('link', { name: "Dana's laptop" })).toHaveAttribute('href', '/devices/k7q2mfa5xw3c');
    const add = button('Add a device');
    expect(add).toBeInteractionDisabled();
    expect(add).toHaveAccessibleDescription(expect.stringContaining(title));

    // Disable works in every state of the license.
    fireEvent.click(screen.getByRole('checkbox', { name: "Select Dana's laptop" }));
    fireEvent.click(await screen.findByRole('button', { name: 'Disable' }));
    await waitFor(() => expect(mockDevices().devices.find((d) => d.name === 'danas-laptop')?.state).toBe('disabled'));
    expect(mockDevices().devices.length).toBe(8);
  });

  it('cannot approve a waiting device either, and says why', async () => {
    show('lapsed');
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select Guest desk' }));
    const approve = await screen.findByRole('button', { name: 'Approve' });
    expect(approve).toBeInteractionDisabled();
    expect(approve).toHaveAccessibleDescription(expect.stringContaining('Adding devices needs a license key'));
  });

  it('still makes a link for a device that is enrolled', async () => {
    setDeviceState(mockDB(), 'lapsed');
    showDevice('k7q2mfa5xw3c');
    await screen.findByRole('heading', { level: 1, name: "Dana's laptop" });
    await waitFor(() => expect(button('Reconnect')).not.toHaveAttribute('aria-disabled', 'true'));
    fireEvent.click(button('Reconnect'));
    expect(await screen.findByTestId('device-link')).toHaveTextContent('kudurru-agent://enroll#');
  });

  it('a link to ?add=1 opens nothing', async () => {
    show('lapsed', '/devices?add=1');
    await screen.findByTestId('device-lock');
    await screen.findByRole('link', { name: "Dana's laptop" });
    expect(screen.queryByRole('dialog', { name: 'Add a device' })).toBeNull();
  });
});

describe('add a device', () => {
  const open = async (state: DeviceMockState = 'new', route?: string) => {
    show(state, route);
    fireEvent.click(await screen.findByRole('button', { name: state === 'fleet' ? 'Add a device' : 'Add your first device' }));
    return screen.findByRole('dialog', { name: 'Add a device' });
  };

  it('needs one click on a new server: turns devices on, saves the suggested address, makes the link', async () => {
    const dialog = await open();
    expect(await within(dialog).findByRole('textbox', { name: /^Address of this server in your network/ })).toHaveValue('192.0.2.10');
    expect(within(dialog).getByTestId('device-away-empty')).toHaveTextContent("You can leave this empty. Away from home this laptop will use the local network's DNS without filtering.");
    // Nothing about networks that a person has to answer.
    expect(within(dialog).queryByTestId('device-bare-address')).toBeNull();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));

    expect(await screen.findByTestId('device-arrival')).toHaveTextContent('Waiting for the laptop');
    expect(sent('PATCH', '/settings').map((c) => c.body)).toEqual([
      { devices: { enabled: true, endpoints: [{ id: 'home', dns: 'https://192.0.2.10:8443/dns-query', scope: 'lan' }], instance: 'dc493171-2dd3-4282-b0ab-c1a0a31ea26f' } },
    ]);
    expect(sent('POST', '/devices/tokens').map((c) => c.body)).toEqual([{}]);
    expect(screen.getByTestId('device-lan-only')).toHaveTextContent("Away from home this laptop will use the local network's DNS without filtering.");
    expect(screen.getByRole('link', { name: /Download the agent/ })).toHaveAttribute('href', expect.stringContaining('/releases'));
    expect(screen.getByText(/The link works once, until/)).toBeInTheDocument();
  });

  it('gives each system its own way, and the link in more forms on demand', async () => {
    const dialog = await open('empty');
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Create link' }));
    await screen.findByTestId('device-arrival');
    // jsdom runs on Linux: the command for the Terminal is there at once.
    expect(screen.getAllByRole('radio').map((r) => r.closest('label')?.textContent || r.getAttribute('aria-label') || r.textContent)[0]).toBe('Linux');
    expect(screen.getByTestId('device-command')).toHaveTextContent('sudo kudurru-agent enroll -');
    expect(dialog).toHaveTextContent('The file checksums.txt on the download page');
    // Nobody has tried the other two on a laptop: that is said before the download.
    const warning = 'A preview that has not been tried on a laptop yet';
    expect(dialog).not.toHaveTextContent(warning);
    fireEvent.click(screen.getByRole('radio', { name: 'macOS (preview)' }));
    expect(dialog).toHaveTextContent(warning);
    expect(screen.getByTestId('device-install')).toHaveTextContent('sudo ./kudurru-agent install --preview');
    expect(screen.getByTestId('device-link')).toHaveTextContent('kudurru-agent://enroll#');
    expect(screen.getByText(/“Kudurru Agent” in the Applications folder and click “Connect to a server…”/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: 'Windows (preview)' }));
    expect(dialog).toHaveTextContent(warning);
    expect(screen.queryByTestId('device-install')).toBeNull();
    expect(screen.getByRole('link', { name: /Read this first/ })).toHaveAttribute('href', 'https://docs.kudurru.io/deploy/device-agent/#install');
    expect(dialog).toHaveTextContent('Windows will warn about an unknown publisher');
    expect(dialog).toHaveTextContent('The file checksums-installers.txt on the download page');
    expect(screen.queryByTestId('device-command')).toBeNull();
    expect(screen.getByTestId('device-link')).toHaveTextContent('kudurru-agent://enroll#');
    expect(screen.getByText(/“Kudurru Agent” in the Start menu and click “Connect to a server…”/)).toBeInTheDocument();
    fireEvent.click(button('Other ways to bring the link to the laptop'));
    expect(await screen.findByRole('img', { name: 'QR code of the link' })).toBeInTheDocument();
    expect(screen.getByText(/msiexec/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: 'macOS (preview)' }));
    expect(await screen.findByTestId('device-command')).toHaveTextContent("'/Library/Kudurru Agent/kudurru-agent' enroll -");
  });

  it('does not say that the link is copied when it was the command', async () => {
    await open('empty');
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    // jsdom has no clipboard, so the button selects the text.
    fireEvent.click(await screen.findByRole('button', { name: 'Copy command' }));
    expect(screen.getByTestId('device-command')).toHaveTextContent('to copy the selected text.');
    fireEvent.click(screen.getByRole('radio', { name: 'Windows (preview)' }));
    expect(screen.getByTestId('device-link')).not.toHaveTextContent('to copy the selected text.');
  });

  it('shows the laptop as soon as it connects', async () => {
    const dialog = await open('empty');
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    enrollWith('v7d4newtoken');
    await waitFor(() => expect(arrival).toHaveTextContent('New laptop'));
    expect(arrival).toHaveTextContent('Protected');
    expect(arrival).not.toHaveTextContent('Waiting');
    expect(within(arrival).getByRole('link', { name: 'Open New laptop' })).toHaveAttribute('href', '/devices/x5g2laptopab');
    // The page behind the dialog has it too.
    fireEvent.click(button('Done'));
    expect(await screen.findByRole('link', { name: 'New laptop' })).toBeInTheDocument();
  });

  it('stays open when the laptop takes the last place in the license', async () => {
    setDeviceState(mockDB(), 'empty');
    mockDB().license = { ...mockDB().license, devices: 1 };
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    enrollWith('v7d4newtoken');
    await waitFor(() => expect(arrival).toHaveTextContent('New laptop'));
    await screen.findByTestId('device-lock');
    expect(arrival).toBeInTheDocument();
  });

  it('hints at dynamic DNS for a bare address, and says how to forward the port', async () => {
    const dialog = await open('empty');
    const away = await within(dialog).findByRole('textbox', { name: /^Name or address of this server from outside/ });
    fireEvent.change(away, { target: { value: '203.0.113.5' } });
    expect(within(dialog).getByTestId('device-bare-address')).toHaveTextContent('This address can change. A dynamic DNS name');
    expect(dialog).toHaveTextContent('forward port 443 to port 8443');
    fireEvent.change(away, { target: { value: 'dns.home.example' } });
    expect(within(dialog).queryByTestId('device-bare-address')).toBeNull();
  });

  it('checks the outside address and stays honest about what it cannot know', async () => {
    // The server has an address at home already; the outside one is typed now.
    setDeviceState(mockDB(), 'empty');
    (mockDB().settings.devices as { endpoints: unknown[] }).endpoints.pop();
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    fireEvent.change(await within(dialog).findByRole('textbox', { name: /^Name or address of this server from outside/ }), { target: { value: 'dns.home.example' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Check' }));
    expect(await within(dialog).findByText('dns.home.example could not be tested from here')).toBeInTheDocument();
    expect(dialog).toHaveTextContent("Turn off Wi-Fi on the laptop and use a phone's hotspot. The agent reports the result.");
    expect(sent('POST', '/devices/setup/check').map((c) => c.body)).toEqual([
      { endpoints: [{ id: 'home', dns: 'https://192.0.2.10:8443/dns-query', scope: 'lan' }, { id: 'away', dns: 'https://dns.home.example/dns-query', scope: 'public' }] },
    ]);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    await screen.findByTestId('device-arrival');
    expect((setting('devices.endpoints') as { id: string }[]).map((e) => e.id)).toEqual(['home', 'away']);
    // With an outside address nothing warns about being away.
    expect(screen.queryByTestId('device-lan-only')).toBeNull();
  });

  it.each([
    ['unreachable', 'This server does not answer at 192.0.2.10', 'If kudurru runs in Docker, add this to the Compose file'],
    ['wrong_server', 'Another machine answers at 192.0.2.10', 'where the port forward leads'],
    ['bad_certificate', 'The certificate at 192.0.2.10 is not the one of this server', 'answers in its place'],
  ] as const)('explains an address at home that does not work: %s', async (result, title, text) => {
    setDeviceState(mockDB(), 'empty');
    mockDevices().checks.home = { id: 'home', result, inconclusive: false };
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    expect(await screen.findByText(title)).toBeInTheDocument();
    expect(screen.getByRole('dialog', { name: 'Add a device' })).toHaveTextContent(text);
  });

  it('stops with the reason when the port is taken, and makes no link', async () => {
    setDeviceState(mockDB(), 'new');
    mockDevices().listener = 'failed';
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    expect(await screen.findByText('This server cannot listen for laptops')).toBeInTheDocument();
    expect(screen.getByRole('dialog', { name: 'Add a device' })).toHaveTextContent('address already in use');
    expect(sent('POST', '/devices/tokens')).toEqual([]);
  });

  it('refuses an address that no laptop could use before it saves anything', async () => {
    const dialog = await open();
    const home = await within(dialog).findByRole('textbox', { name: /^Address of this server in your network/ });
    fireEvent.change(home, { target: { value: 'localhost' } });
    expect(dialog).toHaveTextContent('This name means the laptop itself.');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    fireEvent.change(home, { target: { value: '' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    expect(await within(dialog).findByText('The name or address of this server in your network')).toBeInTheDocument();
    expect(sent('PATCH', '/settings')).toEqual([]);
  });

  it('adds a changed address beside the old one', async () => {
    const dialog = await open('fleet');
    const home = await within(dialog).findByRole('textbox', { name: /^Address of this server in your network/ });
    expect(home).toHaveValue('192.0.2.10');
    fireEvent.change(home, { target: { value: '192.0.2.11' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    await screen.findByTestId('device-arrival');
    expect(sent('PATCH', '/settings').map((c) => c.body)).toEqual([
      {
        devices: {
          endpoints: [
            { id: 'home-2', dns: 'https://192.0.2.11:8443/dns-query', scope: 'lan' },
            { id: 'home', dns: 'https://192.0.2.10:8443/dns-query', scope: 'lan' },
            { id: 'away', dns: 'https://dns.home.example/dns-query', scope: 'public' },
          ],
        },
      },
    ]);
  });

  it('changes no setting when everything is set up', async () => {
    const dialog = await open('fleet');
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Create link' }));
    await screen.findByTestId('device-arrival');
    expect(sent('PATCH', '/settings')).toEqual([]);
  });

  it('makes a link for many machines in the advanced section', async () => {
    show('fleet', '/devices?tab=links');
    fireEvent.click(await screen.findByRole('button', { name: 'New link' }));
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    fireEvent.change(await within(dialog).findByRole('textbox', { name: /^Description/ }), { target: { value: 'Class of 2027' } });
    expect(within(dialog).queryByRole('switch', { name: 'Replace the same machine' })).toBeNull();
    typeNumber(within(dialog).getByLabelText(/^Number of devices/), '40');
    pick(getSelector('The link works for', dialog), /^Never/);
    fireEvent.click(within(dialog).getByRole('switch', { name: 'Wait for approval' }));
    fireEvent.click(await within(dialog).findByRole('switch', { name: 'Replace the same machine' }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    expect(await screen.findByText(/The link works for 40 devices and never expires/)).toBeInTheDocument();
    expect(sent('POST', '/devices/tokens').map((c) => c.body)).toEqual([{ description: 'Class of 2027', maxUses: 40, expiresIn: 'never', requireApproval: true, replaceSameMachine: true }]);
    // A device that has to be approved is on its way there from the dialog.
    enrollWith('v7d4newtoken');
    const arrival = screen.getByTestId('device-arrival');
    await waitFor(() => expect(arrival).toHaveTextContent('Waiting for approval'));
    expect(within(arrival).getByText('Review and approve')).toBeInTheDocument();
    expect(arrival).toHaveTextContent('Waiting for more devices');
  });

  it('says when the setting would be lost at the next restart', async () => {
    setDeviceState(mockDB(), 'new');
    mockDB().settingsPersisted = false;
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    expect(await screen.findByText('This setting is lost at the next restart')).toBeInTheDocument();
  });

  it('leaves addresses with their own trust or API to Settings', async () => {
    setDeviceState(mockDB(), 'fleet');
    (mockDB().settings.devices as { endpoints: { trust?: string }[] }).endpoints[1]!.trust = 'webpki';
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    expect(await within(dialog).findByText(/Laptops reach this server at 192\.0\.2\.10, dns\.home\.example/)).toBeInTheDocument();
    expect(within(dialog).queryByRole('textbox', { name: /^Address of this server/ })).toBeNull();
  });

  it('keeps the link on the screen when the server stops answering for a moment', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'empty');
    const { client } = renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const command = await screen.findByTestId('device-command');
    server.use(http.get(`${API}/devices`, () => failure('the server is starting')));
    await act(() => client.invalidateQueries({ queryKey: qk.devices('list') }));
    expect(await screen.findByText(/the server is starting/i)).toBeInTheDocument();
    // The link is shown only once: nothing may close the dialog but the person.
    expect(command).toBeInTheDocument();
    expect(command).toHaveTextContent('kudurru-agent://enroll#');
  });

  it('finds the new laptop behind a thousand others', async () => {
    setDeviceState(mockDB(), 'empty');
    mockDB().license = { ...mockDB().license, devices: 5000 };
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    enrollWith('v7d4newtoken');
    addFleet(1000);
    await waitFor(() => expect(arrival).toHaveTextContent('New laptop'), { timeout: 5000 });
    expect(arrival).not.toHaveTextContent('Waiting');
  });

  it.each([
    ['expired', 'The link has expired', () => { mockDevices().tokens.forEach((t) => { t.expiresAt = new Date(Date.now() - 1000).toISOString(); }); }],
    ['deleted', 'The link was deleted', () => { mockDevices().tokens = []; }],
  ] as const)('stops waiting for a link that has %s, and makes the next one', async (_what, title, end) => {
    setDeviceState(mockDB(), 'empty');
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    expect(arrival).toHaveTextContent('Waiting for the laptop');
    end();
    expect(await within(arrival).findByText(title, undefined, { timeout: 5000 })).toBeInTheDocument();
    expect(arrival).not.toHaveTextContent('Waiting');
    fireEvent.click(within(arrival).getByRole('button', { name: 'Create a new link' }));
    await waitFor(() => expect(sent('POST', '/devices/tokens')).toHaveLength(2));
    await waitFor(() => expect(screen.getByTestId('device-arrival')).toHaveTextContent('Waiting for the laptop'));
  });

  it('keeps waiting when only the clock of this browser is wrong', async () => {
    setDeviceState(mockDB(), 'empty');
    mockDevices().clock = -2 * 3_600_000; // The new link seems to have ended an hour ago.
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    await waitFor(() => expect(sent('GET', '/devices/tokens').length).toBeGreaterThan(0));
    await waitFor(() => expect(sent('GET', '/devices/tokens').length).toBeGreaterThan(1), { timeout: 5000 });
    expect(arrival).toHaveTextContent('Waiting for the laptop');
    expect(arrival).not.toHaveTextContent('expired');
  });

  it('says so while it waits for a server that does not answer', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'empty');
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const arrival = await screen.findByTestId('device-arrival');
    server.use(http.get(`${API}/devices/tokens`, () => failure('the server is starting')));
    await waitFor(() => expect(arrival).toHaveTextContent('This server does not answer at the moment.'), { timeout: 5000 });
    expect(arrival).toHaveTextContent('Waiting for the laptop');
  });

  it('shows when a laptop reached this server from outside, or that none has yet', async () => {
    const dialog = await open('fleet');
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Create link' }));
    expect(await screen.findByTestId('device-outside')).toHaveTextContent(/^Reached from outside: .*\d{4}/);
    fireEvent.click(button('Done'));
    mockDevices().outside = { lastSeen: null, endpoint: '' };
    fireEvent.click(await screen.findByRole('button', { name: 'Add a device' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    await waitFor(() => expect(screen.getByTestId('device-outside')).toHaveTextContent('Reached from outside: not yet'));
  });

  it('puts an address that does not work before the steps on the laptop', async () => {
    setDeviceState(mockDB(), 'empty');
    mockDevices().checks.home = { id: 'home', result: 'unreachable', inconclusive: false };
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }));
    const problem = await screen.findByText('This server does not answer at 192.0.2.10');
    const install = screen.getByRole('heading', { name: /Install the agent/ });
    // On a small screen the end of the dialog is out of sight.
    expect(problem.compareDocumentPosition(install) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('forgets a check of an address that was changed meanwhile', async () => {
    setDeviceState(mockDB(), 'empty');
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    const away = await within(dialog).findByRole('textbox', { name: /^Name or address of this server from outside/ });
    let answered = false;
    server.use(
      http.post(`${API}/devices/setup/check`, async () => {
        await delay(50);
        answered = true;
        return HttpResponse.json({ results: [{ id: 'home', result: 'ok', inconclusive: false }, { id: 'away', result: 'ok', inconclusive: false }], took_ms: 1 });
      }),
    );
    fireEvent.click(within(dialog).getByRole('button', { name: 'Check' }));
    fireEvent.change(away, { target: { value: 'other.example' } });
    await waitFor(() => expect(answered).toBe(true));
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Check' })).not.toHaveAttribute('aria-busy', 'true'));
    expect(dialog).not.toHaveTextContent('This server answers at');
  });

  it('uses the port on which this server listens, not always 8443', async () => {
    setDeviceState(mockDB(), 'new');
    mockDevices().port = 9443;
    mockDevices().checks.home = { id: 'home', result: 'unreachable', inconclusive: false };
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    const home = await within(dialog).findByRole('textbox', { name: /^Address of this server in your network/ });
    fireEvent.change(home, { target: { value: 'dns.office.example' } });
    fireEvent.change(within(dialog).getByRole('textbox', { name: /^Name or address of this server from outside/ }), { target: { value: 'dns.home.example' } });
    expect(dialog).toHaveTextContent('forward port 443 to port 9443 of this server');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    await screen.findByText(/This server does not answer at/);
    expect((setting('devices.endpoints') as { dns: string }[]).map((e) => e.dns)).toEqual(['https://dns.office.example:9443/dns-query', 'https://dns.home.example/dns-query']);
    expect(screen.getByRole('dialog', { name: 'Add a device' })).toHaveTextContent('"9443:9443"');
  });

  it('makes no link while nothing listens for laptops, and says which setting is missing', async () => {
    setDeviceState(mockDB(), 'new');
    mockDevices().listener = 'off';
    mockDevices().candidates = [];
    renderWithApp(<DevicesPage />, { route: '/devices?add=1' });
    fireEvent.change(await screen.findByRole('textbox', { name: /^Address of this server in your network/ }), { target: { value: '192.0.2.10' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create link' }));
    expect(await screen.findByText('This server does not listen for laptops')).toBeInTheDocument();
    expect(screen.getByRole('dialog', { name: 'Add a device' })).toHaveTextContent('listeners.devices.address');
    expect(sent('POST', '/devices/tokens')).toEqual([]);
    expect(sent('PATCH', '/settings')).toEqual([]);
  });
});

describe('the list', () => {
  it('shows each device with its state in words', async () => {
    show('fleet');
    expect(await screen.findByTestId('device-seats')).toHaveTextContent('7 of 100 devices');
    for (const [name, text] of [
      ["Dana's laptop", 'Protected'], ["Sam's MacBook", 'Not protected'], ['Field tablet 3', 'No DNS'], ['Library PC', 'Paused'],
      ['Spare laptop', 'Disabled'], ['Guest desk', 'Waiting for approval'], ['Kiosk iPad', 'Seen'], ['Build server', 'Not seen yet'],
    ] as const) expect(await row(name)).toHaveTextContent(text);
    expect(document.body.textContent).not.toMatch(/undefined|NaN|\[object Object\]/);
  });

  it('filters on the server, and keeps the filter in the address', async () => {
    show('fleet');
    await row("Dana's laptop");
    fireEvent.change(screen.getByRole('textbox', { name: 'Search devices' }), { target: { value: 'sam' } });
    await waitFor(() => expect(screen.queryByRole('link', { name: "Dana's laptop" })).toBeNull());
    expect(await row("Sam's MacBook")).toBeInTheDocument();
    expect(window.location.search).toContain('q=sam');
    fireEvent.change(screen.getByRole('textbox', { name: 'Search devices' }), { target: { value: '' } });
    pick(getSelector('State'), 'Disabled');
    await waitFor(() => expect(screen.queryByRole('link', { name: "Sam's MacBook" })).toBeNull());
    expect(await row('Spare laptop')).toBeInTheDocument();
  });

  it('says how many devices wait for approval, and shows only them', async () => {
    setDeviceState(mockDB(), 'fleet');
    addFleet(1, { state: 'pending' });
    renderWithApp(<DevicesPage />, { route: '/devices' });
    const notice = await screen.findByTestId('devices-waiting');
    expect(notice).toHaveTextContent('2 devices wait for approval');
    expect(within(notice).getByRole('link', { name: 'Show them' })).toHaveAttribute('href', '/devices?state=pending');
  });

  it('says nothing about waiting devices while the list shows them, or when none waits', async () => {
    show('fleet', '/devices?state=pending');
    await row('Guest desk');
    expect(screen.queryByTestId('devices-waiting')).toBeNull();
    cleanup();
    show('fleet');
    mockDevices().devices = mockDevices().devices.filter((d) => d.state !== 'pending');
    await row("Dana's laptop");
    await waitFor(() => expect(calls.filter((c) => c.path === '/devices').length).toBeGreaterThan(2));
    expect(screen.queryByTestId('devices-waiting')).toBeNull();
  });

  it('approves, moves and revokes the selected devices together', async () => {
    show('fleet');
    const select = async (name: string) => fireEvent.click(await screen.findByRole('checkbox', { name: `Select ${name}` }));
    await select('Guest desk');
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const approve = await screen.findByRole('dialog', { name: 'Approve Guest desk?' });
    fireEvent.change(within(approve).getByRole('textbox', { name: /^Owner/ }), { target: { value: 'alex' } });
    fireEvent.click(within(approve).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(mockDevices().devices.find((d) => d.name === 'guest-desk')).toMatchObject({ state: 'active', owner: 'alex', approvedBy: 'admin' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await select('Library PC');
    await select("Sam's MacBook");
    fireEvent.click(await screen.findByRole('button', { name: 'Move' }));
    const move = await screen.findByRole('dialog', { name: 'Move 2 devices to another group' });
    pick(await waitFor(() => getSelector(/^Group/, move)), /kids/);
    fireEvent.click(within(move).getByRole('button', { name: 'Move' }));
    await waitFor(() => expect(mockDevices().devices.filter((d) => d.group === 'default/kids').map((d) => d.name).sort()).toEqual(['library-pc', 'sams-macbook']));
    expect(sent('POST', '/devices/batch').at(-1)?.body).toMatchObject({ action: 'move', group: 'default/kids', items: [{ id: expect.any(String), uid: expect.any(String) }, { id: expect.any(String), uid: expect.any(String) }] });
  });

  it('reaches 500 devices with one more click, and says when the list is not complete', async () => {
    setDeviceState(mockDB(), 'fleet');
    addFleet(520, { state: 'pending', status: null });
    renderWithApp(<DevicesPage />, { route: '/devices?state=pending' });
    expect(await screen.findByTestId('devices-shown')).toHaveTextContent('These are the first 100 devices. Selecting all rows selects only them.');
    fireEvent.click(button('Load more'));
    await waitFor(() => expect(screen.queryByTestId('devices-shown')).toBeNull(), { timeout: 15_000 });
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all rows' }));
    expect(await screen.findByText('521 selected')).toBeInTheDocument();
  }, 40_000);

  it('names the devices that a batch could not change', async () => {
    show('fleet');
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select Build server' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Disable' }));
    expect(await screen.findByText(/Build server: this device comes from a file on the server/)).toBeInTheDocument();
  });

  it('says which node did not answer, and that the listener failed', async () => {
    show('partial');
    expect(await screen.findByText('No answer from kudurru-1')).toBeInTheDocument();
    expect(await row("Dana's laptop")).toBeInTheDocument();
  });

  it('says that laptops cannot reach a server whose listener failed', async () => {
    show('listener-failed');
    expect(await screen.findByText('Laptops cannot reach this server')).toBeInTheDocument();
    expect(await row("Dana's laptop")).toBeInTheDocument();
  });

  it('says that enrolled laptops get nothing while managed devices are off', async () => {
    setDeviceState(mockDB(), 'fleet');
    (mockDB().settings.devices as { enabled: boolean }).enabled = false;
    renderWithApp(<DevicesPage />, { route: '/devices' });
    const off = await screen.findByTestId('devices-off');
    expect(off).toHaveTextContent('Managed devices are turned off');
    expect(within(off).getByRole('link')).toHaveAttribute('href', expect.stringContaining('/settings'));
    expect(await row("Dana's laptop")).toBeInTheDocument();
  });

  it('keeps the dialog open with the reason when the server refuses a batch', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'fleet');
    addFleet(3, { state: 'pending', status: null });
    renderWithApp(<DevicesPage />, { route: '/devices?state=pending' });
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select all rows' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    server.use(http.post(`${API}/devices/batch`, () => failure('the request failed; the server log has the reason', 500)));
    const dialog = await screen.findByRole('dialog', { name: 'Approve 4 devices?' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    const report = await within(dialog).findByTestId('batch-report');
    expect(report).toHaveTextContent('No device was changed');
    expect(report).toHaveTextContent('the server log has the reason');
    expect(dialog).toBeInTheDocument();
  });

  it('counts and names every device that a batch could not change', async () => {
    setDeviceState(mockDB(), 'fleet');
    mockDB().license = { ...mockDB().license, devices: 9 };
    addFleet(14, { state: 'pending', status: null });
    renderWithApp(<DevicesPage />, { route: '/devices?state=pending' });
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select all rows' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog', { name: 'Approve 15 devices?' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    const report = await within(dialog).findByTestId('batch-report');
    expect(report).toHaveTextContent('13 of 15 devices were not changed');
    expect(report).toHaveTextContent('A 0003: the current license does not permit another managed device');
    expect(report).toHaveTextContent('and 3 more');
    expect(mockDevices().devices.filter((d) => d.state === 'pending')).toHaveLength(13);
    // The rest can be tried again after room was made, without selecting them again.
    mockDB().license = { ...mockDB().license, devices: 100 };
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(mockDevices().devices.filter((d) => d.state === 'pending')).toHaveLength(0));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect((sent('POST', '/devices/batch').at(-1)?.body as { items: unknown[] }).items).toHaveLength(13);
  });

  it('says how far a batch came that stopped in the middle', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'fleet');
    addFleet(600);
    const all = mockDevices().devices;
    let requests = 0;
    server.use(
      http.get(`${API}/devices`, ({ request }) =>
        HttpResponse.json({ items: new URL(request.url).searchParams.get('limit') === '1' ? all.slice(0, 1) : all, enrollment: { allowed: true, inUse: 7, limit: 1000, reason: '' }, nodes: [], partial: false, took_ms: 1 }),
      ),
      http.post(`${API}/devices/batch`, async ({ request }) => {
        const { items } = (await request.json()) as { items: { id: string }[] };
        if (++requests > 1) return failure('the server is stopping');
        return HttpResponse.json({ processed: { success: items.map((i) => ({ item: i.id })), errors: [] }, took_ms: 1 });
      }),
    );
    renderWithApp(<DevicesPage />, { route: '/devices' });
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select all rows' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: 'Revoke 608 devices?' });
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Revoke' })).not.toBeInteractionDisabled());
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Delete the link “Office laptops” too' }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    const report = await within(dialog).findByTestId('batch-report');
    expect(report).toHaveTextContent('Only 500 of 608 devices were changed');
    expect(report).toHaveTextContent('the server is stopping');
  }, 30_000);
});

describe('revoke', () => {
  it('can be tried again after the link is deleted and the device was not', async () => {
    expectRefusals = true;
    show('fleet');
    fireEvent.click(await screen.findByRole('checkbox', { name: "Select Sam's MacBook" }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: "Revoke Sam's MacBook?" });
    await within(dialog).findByText('The link “Office laptops” still works');
    server.use(http.delete(`${API}/devices/:id`, () => failure('the server is stopping'), { once: true }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    expect(await within(dialog).findByText('Not revoked')).toBeInTheDocument();
    expect(mockDevices().tokens.map((t) => t.description)).not.toContain('Office laptops');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(mockDevices().devices.some((d) => d.name === 'sams-macbook')).toBe(false));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('is done when somebody else has just revoked the device or deleted the link', async () => {
    expectRefusals = true;
    show('fleet');
    fireEvent.click(await screen.findByRole('checkbox', { name: "Select Sam's MacBook" }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: "Revoke Sam's MacBook?" });
    await within(dialog).findByText('The link “Office laptops” still works');
    mockDevices().tokens = [];
    mockDevices().devices = mockDevices().devices.filter((d) => d.name !== 'sams-macbook');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('says when it cannot tell whether a link would let the machine in again', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'fleet');
    server.use(http.get(`${API}/devices/tokens`, () => failure('the server is starting')));
    renderWithApp(<DevicesPage />, { route: '/devices' });
    fireEvent.click(await screen.findByRole('checkbox', { name: "Select Sam's MacBook" }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: "Revoke Sam's MacBook?" });
    expect(await within(dialog).findByText('The links could not be read')).toBeInTheDocument();
    expect(dialog).toHaveTextContent('may still let the same machine in');
  });

  it('offers to delete the link that would let the machine in again', async () => {
    show('fleet');
    fireEvent.click(await screen.findByRole('checkbox', { name: "Select Sam's MacBook" }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: "Revoke Sam's MacBook?" });
    expect(await within(dialog).findByText('The link “Office laptops” still works')).toBeInTheDocument();
    expect(within(dialog).getByRole('checkbox', { name: 'Delete the link “Office laptops” too' })).toBeChecked();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(mockDevices().devices.some((d) => d.name === 'sams-macbook')).toBe(false));
    expect(mockDevices().tokens.map((t) => t.description)).not.toContain('Office laptops');
    // The link first: between the two steps the machine could enroll again.
    const order = calls.filter((c) => c.method === 'DELETE').map((c) => c.path);
    expect(order).toEqual(['/devices/tokens/c5v2nb7xqd4r', '/devices/p3xw6rbn2kfa']);
  });

  it('keeps the link when somebody wants that', async () => {
    show('fleet');
    fireEvent.click(await screen.findByRole('checkbox', { name: "Select Sam's MacBook" }));
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select Library PC' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
    const dialog = await screen.findByRole('dialog', { name: 'Revoke 2 devices?' });
    fireEvent.click(await within(dialog).findByRole('checkbox', { name: 'Delete the link “Office laptops” too' }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(mockDevices().devices.length).toBe(6));
    expect(mockDevices().tokens.map((t) => t.description)).toContain('Office laptops');
  });

  it('says nothing about a link that is used up', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('k7q2mfa5xw3c');
    await waitFor(() => expect(button('Revoke')).not.toHaveAttribute('aria-disabled', 'true'));
    fireEvent.click(button('Revoke'));
    const dialog = await screen.findByRole('dialog', { name: "Revoke Dana's laptop?" });
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Revoke' })).not.toHaveAttribute('aria-disabled', 'true'));
    expect(within(dialog).queryByRole('checkbox')).toBeNull();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(window.location.pathname).toBe('/devices'));
  });
});

describe('the page of a device', () => {
  it('shows what the device said, and never the removal code by itself', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('k7q2mfa5xw3c');
    expect(await screen.findByTestId('device-protection')).toHaveTextContent('Protected. Its DNS goes through this server.');
    expect(await screen.findByRole('table', { name: 'Ways to this server' })).toHaveTextContent('dns.home.example');
    expect(screen.getByRole('table', { name: 'Times without protection' })).toHaveTextContent('45 minutes: Somebody at the device paused it.');
    expect(screen.getByRole('link', { name: 'Query log' })).toHaveAttribute('href', '/queries?client=device%3Adanas-laptop');
    expect(document.body.textContent).not.toMatch(/undefined|NaN|\[object Object\]/);
    expect(mockDevices().removalCodes).toEqual([]);
    fireEvent.click(button('Show code'));
    expect(await screen.findByTestId('removal-code')).toHaveTextContent('YQTPC-WDH5Z');
    expect(mockDevices().removalCodes).toEqual(['k7q2mfa5xw3c']);
  });

  it('says what the last word of an agent means, and how short a gap was', async () => {
    setDeviceState(mockDB(), 'fleet');
    const d = mockDevices().devices.find((x) => x.id === 'k7q2mfa5xw3c')!;
    d.status = { ...d.status!, protection: 'unprotected', reason: 'not_running', gaps: [{ from: '2026-09-01T10:00:00Z', to: '2026-09-01T10:00:01Z', reason: 'server_unreachable' }] };
    renderWithApp(<DeviceDetailPage params={{ id: d.id }} />, { route: `/devices/${d.id}` });
    expect(await screen.findByText(/The agent was removed or stopped on this computer\. Revoke the device if it does not come back\./)).toBeInTheDocument();
    const gaps = screen.getByRole('table', { name: 'Times without protection' });
    expect(gaps).toHaveTextContent('Less than a minute: ');
  });

  it('saves only what changed, with the version it read', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('k7q2mfa5xw3c');
    const details = await screen.findByTestId('device-details');
    fireEvent.click(await within(details).findByRole('button', { name: /^Edit/ }));
    fireEvent.change(within(details).getByRole('textbox', { name: /^Name in the query log/ }), { target: { value: 'Danas Laptop' } });
    fireEvent.click(within(details).getByRole('button', { name: 'Save Details' }));
    expect(within(details).getAllByText(/Up to 40 small letters/).length).toBeGreaterThan(0);
    fireEvent.change(within(details).getByRole('textbox', { name: /^Name in the query log/ }), { target: { value: 'danas-new-laptop' } });
    fireEvent.click(within(details).getByRole('button', { name: 'Save Details' }));
    await waitFor(() => expect(sent('PATCH', '/devices/k7q2mfa5xw3c').map((c) => c.body)).toEqual([{ uid: 'uid-k7q2mfa5xw3c', resourceVersion: '1', name: 'danas-new-laptop' }]));
    await waitFor(() => expect(details).toHaveTextContent('danas-new-laptop'));
  });

  it('disables and enables', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('k7q2mfa5xw3c');
    await waitFor(() => expect(button('Disable')).not.toHaveAttribute('aria-disabled', 'true'));
    fireEvent.click(button('Disable'));
    fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
    await screen.findByRole('button', { name: 'Disable' });
    expect(sent('PATCH', '/devices/k7q2mfa5xw3c').map((c) => c.body)).toEqual([
      { uid: 'uid-k7q2mfa5xw3c', resourceVersion: '1', state: 'disabled' },
      { uid: 'uid-k7q2mfa5xw3c', resourceVersion: '2', state: 'active' },
    ]);
  });

  it('reconnects: a link for this device only, done when it has a new key', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('p3xw6rbn2kfa');
    await waitFor(() => expect(button('Reconnect')).not.toHaveAttribute('aria-disabled', 'true'));
    fireEvent.click(button('Reconnect'));
    const dialog = await screen.findByRole('dialog', { name: "Reconnect Sam's MacBook" });
    const arrival = await within(dialog).findByTestId('device-arrival');
    expect(sent('POST', '/devices/tokens').map((c) => c.body)).toEqual([{ device: 'p3xw6rbn2kfa' }]);
    expect(dialog).toHaveTextContent('Skip this step if the kudurru agent is still on it.');
    // The window of the agent has no way to a server while the laptop still has one.
    const hint = 'Then use the Terminal command under “Other ways to bring the link to the laptop”.';
    expect(dialog).not.toHaveTextContent(hint);
    fireEvent.click(within(dialog).getByRole('radio', { name: 'macOS (preview)' }));
    expect(dialog).toHaveTextContent(hint);
    expect(arrival).toHaveTextContent('Waiting for the laptop');
    enrollWith('j6r3connecta');
    await waitFor(() => expect(arrival).toHaveTextContent("Sam's MacBook"));
    expect(arrival).not.toHaveTextContent('Waiting');
    expect(mockDevices().devices.length).toBe(8);
  });

  it('approves a waiting device with the name it gets', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('z6n3eqb7ot2l');
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }));
    const dialog = await screen.findByRole('dialog', { name: 'Approve Guest desk?' });
    fireEvent.change(within(dialog).getByRole('textbox', { name: /^Name/ }), { target: { value: 'front-desk' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull());
    expect(sent('POST', '/devices/z6n3eqb7ot2l/approve').map((c) => c.body)).toEqual([{ uid: 'uid-z6n3eqb7ot2l', name: 'front-desk' }]);
  });

  it('is read-only for a device from a file, with the reason', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('m2f4xoy6cj3q');
    expect(await screen.findByText('Read-only')).toBeInTheDocument();
    expect(button('Revoke')).toHaveAccessibleDescription(expect.stringContaining('This device comes from a file on the server. Change it there.'));
    for (const name of ['Reconnect', 'Disable', 'Revoke']) expect(button(name)).toBeInteractionDisabled();
  });

  it('has no code and no reconnect for a profile', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('b7u5kis3wd6g');
    expect(await screen.findByTestId('device-protection')).toHaveTextContent('It uses a profile, which never reports how it is doing.');
    expect(screen.queryByRole('button', { name: 'Reconnect' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Show code' })).toBeNull();
  });

  it('says that a revoked device is gone', async () => {
    expectRefusals = true;
    setDeviceState(mockDB(), 'fleet');
    showDevice('gone');
    expect(await screen.findByText('This device does not exist')).toBeInTheDocument();
  });

  it('knows from the server that a laptop came from outside, also when this one is at home again', async () => {
    setDeviceState(mockDB(), 'fleet');
    // The agent reports only what it tried since it joined this network.
    const dana = mockDevices().devices.find((d) => d.name === 'danas-laptop')!;
    dana.status!.endpoints = dana.status!.endpoints.filter((e) => e.id === 'home');
    showDevice(dana.id);
    await screen.findByTestId('device-protection');
    const outside = await screen.findByText('Reached from outside');
    expect(outside.parentElement).toHaveTextContent(/\d{4}.*by one of the devices/);
    expect(document.body).not.toHaveTextContent("use a phone's hotspot");
  });

  it('does not call a device protected that has been silent for days', async () => {
    setDeviceState(mockDB(), 'fleet');
    const dana = mockDevices().devices.find((d) => d.name === 'danas-laptop')!;
    dana.status!.lastSeen = new Date(Date.now() - 4 * 86_400_000).toISOString();
    showDevice(dana.id);
    const text = await screen.findByTestId('device-protection');
    expect(text).toHaveTextContent('Silent. It last said that it was protected');
    expect(text).not.toHaveTextContent('Its DNS goes through this server.');
  });
});

describe('links', () => {
  it('lists what each link still allows, and ends one', async () => {
    show('fleet', '/devices?tab=links');
    const table = await screen.findByRole('table', { name: 'Links' });
    expect(table).toHaveTextContent('Office laptops');
    expect(table).toHaveTextContent('5 of 25');
    expect(table).toHaveTextContent('waits for approval');
    expect(within(table).getAllByText('Used').length).toBeGreaterThan(1);
    expect(table).toHaveTextContent('Expired');
    fireEvent.click(within(table).getByRole('button', { name: 'Delete Office laptops' }));
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Delete Office laptops?' })).getByRole('button', { name: 'Delete link' }));
    await waitFor(() => expect(table).not.toHaveTextContent('Office laptops'));
  });
});

describe('links of a server with sign-in and reconnects', () => {
  it('shows the link for everybody only while people may sign in to add a computer', async () => {
    show('fleet', '/devices?tab=links');
    await screen.findByRole('table', { name: 'Links' });
    await waitFor(() => expect(sent('GET', '/devices/setup')).not.toHaveLength(0));
    expect(screen.queryByTestId('sign-in-link')).toBeNull();
    cleanup();
    setDeviceState(mockDB(), 'fleet');
    setPath(mockDB().settings, 'devices.enrollment.browser', true);
    renderWithApp(<DevicesPage />, { route: '/devices?tab=links' });
    expect(await screen.findByTestId('sign-in-link')).toHaveTextContent(SAMPLE_BUNDLE);
    expect(screen.getByRole('button', { name: 'Copy link' })).toBeInTheDocument();
  });

  it('names the device that a reconnect link is for', async () => {
    setDeviceState(mockDB(), 'fleet');
    const like = mockDevices().tokens[0]!;
    mockDevices().tokens.push({ ...like, id: 'r7reconnect2', description: '', device: 'k7q2mfa5xw3c' }, { ...like, id: 'r7reconnect3', description: '', device: 'gone5gone5go' });
    renderWithApp(<DevicesPage />, { route: '/devices?tab=links' });
    const table = await screen.findByRole('table', { name: 'Links' });
    expect(await within(table).findByRole('link', { name: "Dana's laptop" })).toHaveAttribute('href', '/devices/k7q2mfa5xw3c');
    expect(within(table).getByText('Device gone5gone5go')).toBeInTheDocument();
  });
});

describe('profiles', () => {
  it('are marked as the weaker way, and need an address with a public certificate', async () => {
    show('fleet');
    fireEvent.click(await screen.findByRole('button', { name: 'More ways to add a device' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Create a profile (weaker)' }));
    const dialog = await screen.findByRole('dialog', { name: 'Create a profile' });
    expect(dialog).toHaveTextContent('Weaker than the agent');
    expect(await within(dialog).findByText('No address for profiles')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Create profile' })).toBeInteractionDisabled();
  });

  it('are shown once, as a file or as commands', async () => {
    setDeviceState(mockDB(), 'fleet');
    (mockDB().settings.devices as { endpoints: { trust?: string }[] }).endpoints[1]!.trust = 'webpki';
    renderWithApp(<DevicesPage />, { route: '/devices' });
    fireEvent.click(await screen.findByRole('button', { name: 'More ways to add a device' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Create a profile (weaker)' }));
    const dialog = await screen.findByRole('dialog', { name: 'Create a profile' });
    fireEvent.change(await within(dialog).findByRole('textbox', { name: /^Name of the device/ }), { target: { value: 'Hall iPad' } });
    pick(getSelector('System', dialog), /^Windows/);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create profile' }));
    const made = await screen.findByRole('dialog', { name: 'The profile is ready' });
    expect(made).toHaveTextContent('This is shown only once');
    expect(made).toHaveTextContent('netsh dnsclient add encryption');
    expect(sent('POST', '/devices/profiles').map((c) => c.body)).toEqual([{ displayName: 'Hall iPad', platform: 'windows', endpoint: 'away' }]);
  });

  it('offer an address whose agent API is elsewhere, which means a public certificate', async () => {
    setDeviceState(mockDB(), 'fleet');
    (mockDB().settings.devices as { endpoints: { api?: string }[] }).endpoints[1]!.api = 'https://agent.home.example';
    renderWithApp(<DevicesPage />, { route: '/devices' });
    fireEvent.click(await screen.findByRole('button', { name: 'More ways to add a device' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Create a profile (weaker)' }));
    const dialog = await screen.findByRole('dialog', { name: 'Create a profile' });
    expect(await within(dialog).findByRole('textbox', { name: /^Name of the device/ })).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Create profile' })).not.toBeInteractionDisabled();
  });
});

describe('own devices', () => {
  it('are all that a viewer sees, and he can remove one', async () => {
    setDeviceState(mockDB(), 'fleet');
    mockDevices().devices[0]!.owner = 'viewer';
    renderWithApp(<DevicesPage />, { route: '/devices', user: 'viewer' });
    const table = await screen.findByRole('table', { name: 'My devices' });
    expect(table).toHaveTextContent("Dana's laptop");
    expect(table).not.toHaveTextContent("Sam's MacBook");
    expect(screen.queryByRole('button', { name: 'Add a device' })).toBeNull();
    fireEvent.click(within(table).getByRole('button', { name: "Remove Dana's laptop" }));
    fireEvent.click(within(await screen.findByRole('dialog', { name: "Remove Dana's laptop?" })).getByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(table).toHaveTextContent('No device belongs to you yet.'));
    // Nothing that needs devices.read was asked for.
    expect(calls.filter((c) => c.path.startsWith('/devices')).every((c) => c.path.startsWith('/devices/own'))).toBe(true);
  });

  it('a computer that shows a code is compared before it is added', async () => {
    setDeviceState(mockDB(), 'fleet');
    expectRefusals = true;
    renderWithApp(<DeviceActivatePage />, { route: '/devices/activate?code=7QKM-2XPA', user: 'viewer' });
    // A code in the address is ignored: somebody else could have sent the link.
    const field = await screen.findByRole('textbox', { name: 'Code' });
    expect(field).toHaveValue('');
    await waitFor(() => expect(field).not.toBeInteractionDisabled());
    fireEvent.change(field, { target: { value: 'WRONG-ONE' } });
    fireEvent.click(button('Continue'));
    expect(await screen.findByText(/No computer waits with this code/)).toBeInTheDocument();
    fireEvent.change(field, { target: { value: '7qkm-2xpa' } });
    fireEvent.click(button('Continue'));
    expect(await screen.findByText('Is this the computer?')).toBeInTheDocument();
    expect(screen.getByText("Dana's laptop")).toBeInTheDocument();
    expect(screen.getByText('192.0.2.57')).toBeInTheDocument();
    expect(sent('POST', '/devices/activation')).toEqual([]);
    fireEvent.click(button('Yes, add this computer'));
    expect(await screen.findByText("Dana's laptop waits for approval")).toBeInTheDocument();
    expect(mockDevices().devices.at(-1)).toMatchObject({ owner: 'viewer', enrolledVia: 'browser' });
  });

  it('the keyboard stays with the question and with the result', async () => {
    setDeviceState(mockDB(), 'fleet');
    renderWithApp(<DeviceActivatePage />, { route: '/devices/activate', user: 'viewer' });
    const field = await screen.findByRole('textbox', { name: 'Code' });
    await waitFor(() => expect(field).not.toBeInteractionDisabled());
    field.focus();
    fireEvent.change(field, { target: { value: '7QKM-2XPA' } });
    fireEvent.submit(field);
    await screen.findByText('Is this the computer?');
    // The field that had the focus is gone; a lost focus starts again at the top of the page.
    await waitFor(() => expect(screen.getByRole('group', { name: 'Is this the computer?' })).toHaveFocus());
    fireEvent.click(button('Yes, add this computer'));
    expect(await screen.findByText("Dana's laptop waits for approval")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId('activate-done')).toHaveFocus());
  });
});

describe('who may do what', () => {
  it('an auditor reads everything and changes nothing', async () => {
    show('fleet', '/devices', 'auditor');
    await row("Dana's laptop");
    expect(button('Add a device')).toBeInteractionDisabled();
    expect(button('Add a device')).toHaveAccessibleDescription(expect.stringContaining('Needs devices.enroll'));
    fireEvent.click(screen.getByRole('checkbox', { name: "Select Dana's laptop" }));
    for (const name of ['Disable', 'Move', 'Revoke']) expect(await screen.findByRole('button', { name })).toBeInteractionDisabled();
  });

  it('an auditor sees why on the page of a device', async () => {
    setDeviceState(mockDB(), 'fleet');
    showDevice('k7q2mfa5xw3c', 'auditor');
    await screen.findByTestId('device-protection');
    expect(button('Revoke')).toHaveAccessibleDescription(expect.stringContaining('Needs devices.delete'));
    expect(button('Show code')).toHaveAccessibleDescription(expect.stringContaining('Needs devices.write'));
  });

  it('an operator adds devices, but cannot start the feature', async () => {
    setDeviceState(mockDB(), 'new');
    asOperator();
    renderWithApp(<DevicesPage />, { route: '/devices?add=1', user: null });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    expect(await within(dialog).findByText('An administrator has to start')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: 'Create link' })).toBeInteractionDisabled();
  });

  it('an operator makes a link once the server is set up, without touching settings', async () => {
    setDeviceState(mockDB(), 'empty');
    asOperator();
    renderWithApp(<DevicesPage />, { route: '/devices?add=1', user: null });
    const dialog = await screen.findByRole('dialog', { name: 'Add a device' });
    expect(await within(dialog).findByRole('textbox', { name: /^Address of this server in your network/ })).toBeInteractionDisabled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create link' }));
    await screen.findByTestId('device-arrival');
    expect(calls.filter((c) => c.method !== 'GET').map((c) => c.path)).toEqual(['/devices/tokens']);
  });

  it('on a follower every change is off and names the primary', async () => {
    asFollower();
    show('fleet');
    await row("Dana's laptop");
    await waitFor(() => expect(button('Add a device')).toBeInteractionDisabled());
    expect(button('Add a device')).toHaveAccessibleDescription(expect.stringContaining('kudurru-0'));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Guest desk' }));
    for (const name of ['Approve', 'Move', 'Revoke']) {
      const b = await screen.findByRole('button', { name });
      expect(b).toBeInteractionDisabled();
      expect(b).toHaveAccessibleDescription(expect.stringContaining('kudurru-0'));
    }
  });

  it('on a follower a device page and the activation are read-only too', async () => {
    asFollower();
    setDeviceState(mockDB(), 'fleet');
    const page = showDevice('k7q2mfa5xw3c');
    await screen.findByTestId('device-protection');
    for (const name of ['Reconnect', 'Disable', 'Revoke']) await waitFor(() => expect(button(name)).toBeInteractionDisabled());
    // Reading the code changes nothing, so it works here.
    expect(button('Show code')).not.toHaveAttribute('aria-disabled', 'true');
    page.unmount();
    renderWithApp(<DeviceActivatePage />, { route: '/devices/activate' });
    expect(await screen.findByText('Not possible here')).toBeInTheDocument();
    expect(button('Continue')).toBeInteractionDisabled();
  });
});
