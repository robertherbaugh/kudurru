// Managed devices outside their own pages: the settings on the page of a client
// group with the warnings next to them (dev-docs/device-agent.md 4.3, 11.4,
// 11.6), and the rows of devices in the client list, the query log and the
// statistics (9.2): one client per device, under its name.
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { mockDevices, seedDeviceQueries, setDeviceState } from '../mocks/devices';
import { mockDB } from '../mocks/handlers';
import { findSelector, pick } from '../test/controls';
import { server } from '../test/setup';
import { renderWithApp } from '../test/utils';
import ClientDetailPage from './ClientDetailPage';
import ClientsPage from './ClientsPage';
import DashboardPage from './DashboardPage';
import GroupDetailPage from './GroupDetailPage';
import GroupsPage from './GroupsPage';
import QueryLogPage from './QueryLogPage';

let refused: string[] = [];
let read: string[] = [];
const onResponse = ({ request, response }: { request: Request; response: Response }) => {
  const path = new URL(request.url).pathname.replace('/api/v1', '');
  if (response.status >= 400) refused.push(`${request.method} ${path} ${response.status}`);
  else read.push(path);
};
beforeEach(() => {
  refused = [];
  read = [];
  server.events.on('response:mocked', onResponse);
});
afterEach(() => {
  server.events.removeListener('response:mocked', onResponse);
  expect(refused, 'requests the server refused').toEqual([]);
});

const kids = () => mockDB().groups.find((g) => g.metadata.name === 'kids')!;
const showGroup = (name = 'kids', user?: string) => renderWithApp(<GroupDetailPage params={{ ns: 'default', name }} />, { route: `/groups/default/${name}`, ...(user ? { user } : {}) });

async function edit(): Promise<HTMLElement> {
  const section = await screen.findByTestId('section-devices');
  fireEvent.click(await within(section).findByRole('button', { name: 'Edit Managed devices' }));
  return section;
}

describe('the settings of a group', () => {
  it('are absent while nobody uses managed devices', async () => {
    showGroup();
    await screen.findByRole('heading', { level: 1, name: /kids/ });
    await waitFor(() => expect(read).toContain('/devices/setup'));
    await waitFor(() => expect(screen.queryByTestId('section-devices')).toBeNull());
  });

  it('show the defaults in words, and are saved without them', async () => {
    setDeviceState(mockDB(), 'fleet');
    showGroup();
    const section = await screen.findByTestId('section-devices');
    expect(section).toHaveTextContent("Use the network's DNS");
    expect(section).toHaveTextContent('Up to 1 hour');
    expect(within(section).getByRole('link', { name: 'Devices of this group' })).toHaveAttribute('href', '/devices?group=default%2Fkids');
    await edit();
    fireEvent.click(within(section).getByRole('switch', { name: 'Strict mode' }));
    fireEvent.change(within(section).getByRole('textbox', { name: /^Notice/ }), { target: { value: ' Ask Alex. ' } });
    fireEvent.click(within(section).getByRole('button', { name: 'Save Managed devices' }));
    await waitFor(() => expect(kids().spec.devices).toEqual({ strict: true, notice: 'Ask Alex.' }));
    expect(kids().spec.clients?.length).toBeGreaterThan(0);
  });

  it('warn beside "Answer no names" when no address works away from home', async () => {
    setDeviceState(mockDB(), 'empty');
    (mockDB().settings.devices as { endpoints: unknown[] }).endpoints.pop();
    showGroup();
    const section = await edit();
    expect(within(section).queryByTestId('group-closed-warning')).toBeNull();
    expect(within(section).queryByText('Sign-in pages of a Wi-Fi')).toBeNull();
    pick(await findSelector('When this server is out of reach', section), /^Answer no names/);
    expect(await within(section).findByTestId('group-closed-warning')).toHaveTextContent('No DNS away from home');
    expect(section).toHaveTextContent('A network can fake such a page to gain this time; every use is reported.');
    fireEvent.click(within(section).getByRole('button', { name: 'Save Managed devices' }));
    await waitFor(() => expect(kids().spec.devices).toEqual({ failMode: 'closed' }));
    // The warning stays on the page, not only in the form.
    await waitFor(() => expect(within(section).queryByRole('button', { name: 'Save Managed devices' })).toBeNull());
    expect(within(section).getByTestId('group-closed-warning')).toBeInTheDocument();
  });

  it('do not warn when the server has an address for devices that are away', async () => {
    setDeviceState(mockDB(), 'fleet');
    kids().spec.devices = { failMode: 'closed' };
    showGroup();
    const section = await screen.findByTestId('section-devices');
    expect(section).toHaveTextContent('Answer no names');
    expect(section).toHaveTextContent('Up to 5 minutes');
    expect(within(section).queryByTestId('group-closed-warning')).toBeNull();
  });

  it('say what internal domains and trusted networks give away', async () => {
    setDeviceState(mockDB(), 'fleet');
    showGroup();
    const section = await edit();
    expect(section).toHaveTextContent('List only names that are useless without the VPN or the office network: in a foreign network, its DNS server sees them.');
    expect(section).toHaveTextContent('The host must answer only inside the network');
    expect(section).toHaveTextContent('If it can be reached from the Internet, any network can pass for the trusted one');
    fireEvent.click(within(section).getByRole('button', { name: 'Add domain' }));
    fireEvent.change(within(section).getByRole('textbox', { name: 'Internal domains 1' }), { target: { value: 'corp.example' } });
    fireEvent.click(within(section).getByRole('button', { name: 'Add trusted network' }));
    const network = within(section).getByRole('group', { name: 'Trusted network 1' });
    fireEvent.change(within(network).getByRole('textbox', { name: /^Name/ }), { target: { value: 'Head office' } });
    fireEvent.change(within(network).getByRole('textbox', { name: /^Address of a host inside/ }), { target: { value: 'https://dns.home.example/' } });
    expect(network).toHaveTextContent('This is an address of this server.');
    fireEvent.click(within(section).getByRole('button', { name: 'Save Managed devices' }));
    expect(await within(section).findByText('Complete the trusted networks')).toBeInTheDocument();
    expect(kids().spec.devices).toBeUndefined();
    fireEvent.change(within(network).getByRole('textbox', { name: /^Address of a host inside/ }), { target: { value: 'https://intranet.corp.example' } });
    fireEvent.change(within(network).getByRole('textbox', { name: /^Pin of its key/ }), { target: { value: 'sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI=' } });
    fireEvent.click(within(section).getByRole('button', { name: 'Save Managed devices' }));
    await waitFor(() =>
      expect(kids().spec.devices).toEqual({
        internalDomains: ['corp.example'],
        trustedNetworks: [{ name: 'Head office', url: 'https://intranet.corp.example', spki: 'sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI=' }],
      }),
    );
  });

  it('are read-only without clientgroups.write, and stay visible with devices off', async () => {
    kids().spec.devices = { strict: true };
    showGroup('kids', 'viewer');
    const section = await screen.findByTestId('section-devices');
    expect(section).toHaveTextContent('Strict modeOn');
    expect(within(section).getByRole('button', { name: 'Edit Managed devices' })).toBeInteractionDisabled();
    // A viewer has no devices.read: the page does not ask for the setup.
    expect(read.filter((p) => p.startsWith('/devices'))).toEqual([]);
  });
});

describe('devices as clients', () => {
  beforeEach(() => {
    setDeviceState(mockDB(), 'fleet');
    seedDeviceQueries(mockDB());
  });

  it('are one row under the name, from whatever address, with a way to the device', async () => {
    renderWithApp(<ClientsPage />, { route: '/clients' });
    const table = await screen.findByRole('table', { name: 'Clients' });
    const name = await within(table).findByRole('link', { name: 'danas-laptop' });
    expect(name).toHaveAttribute('href', '/clients/device%3Adanas-laptop');
    expect(within(table).getAllByRole('link', { name: 'danas-laptop' })).toHaveLength(1);
    const row = name.closest('tr') as HTMLElement;
    expect(within(row).getByRole('img', { name: 'Managed device' })).toBeInTheDocument();
    expect(await within(row).findByRole('link', { name: 'managed device' })).toHaveAttribute('href', '/devices/k7q2mfa5xw3c');
    // Neither the addresses it used, nor a matcher or an edge block for it.
    expect(row).not.toHaveTextContent('198.51.100.90');
    expect(within(row).queryByRole('checkbox')).toBeNull();
    expect(within(row).queryByRole('button')).toBeNull();
    expect(table).not.toHaveTextContent('device:');
  });

  it('are named without a link when the viewer may not see devices', async () => {
    renderWithApp(<ClientsPage />, { route: '/clients', user: 'viewer' });
    const row = (await screen.findByRole('link', { name: 'danas-laptop' })).closest('tr') as HTMLElement;
    expect(row).toHaveTextContent('managed device');
    expect(within(row).queryByRole('link', { name: 'managed device' })).toBeNull();
    expect(read.filter((p) => p.startsWith('/devices'))).toEqual([]);
  });

  it('have a client page with the group of the device, not of its address', async () => {
    mockDevices().devices.find((d) => d.name === 'danas-laptop')!.group = 'default/kids';
    renderWithApp(<ClientDetailPage params={{ key: 'device:danas-laptop' }} />, { route: '/clients/device%3Adanas-laptop' });
    expect(await screen.findByRole('heading', { level: 1, name: 'danas-laptop' })).toBeInTheDocument();
    expect(await screen.findByRole('link', { name: 'Open the device' })).toHaveAttribute('href', '/devices/k7q2mfa5xw3c');
    const groups = await screen.findByTestId('client-groups');
    await waitFor(() => expect(groups).toHaveTextContent('kidsset for the device'));
    expect(groups).toHaveTextContent('Matched by its key, as a managed device');
    expect(within(groups).queryByRole('button', { name: 'Add' })).toBeNull();
    expect(screen.queryByRole('button', { name: /block/i })).toBeNull();
  });

  it('are members of their own group only', async () => {
    for (const q of mockDB().queries) if (q.client.name === 'device:danas-laptop') q.client.group = 'default/kids';
    showGroup('default');
    const members = await screen.findByRole('table', { name: 'Clients of default' });
    expect(await within(members).findByRole('link', { name: 'library-pc' })).toBeInTheDocument();
    expect(within(members).queryByRole('link', { name: 'danas-laptop' })).toBeNull();
  });

  it('are not offered as members of a new group, because no matcher can name them', async () => {
    renderWithApp(<GroupsPage />, { route: '/groups' });
    await waitFor(() => expect(screen.getByRole('button', { name: 'New group' })).not.toBeInteractionDisabled());
    fireEvent.click(screen.getByRole('button', { name: 'New group' }));
    const wizard = await screen.findByRole('dialog');
    fireEvent.change(within(wizard).getByRole('textbox', { name: /^Name/ }), { target: { value: 'office' } });
    fireEvent.click(within(wizard).getByRole('button', { name: 'Next' }));
    await within(wizard).findByRole('heading', { name: 'Seen in the last 24 hours' });
    expect(within(wizard).getAllByRole('button', { name: /^Add / }).length).toBeGreaterThan(0);
    expect(wizard).not.toHaveTextContent('danas-laptop');
  });

  it('are named in the query log, which leads to the device', async () => {
    renderWithApp(<QueryLogPage />, { route: '/queries?client=device%3Adanas-laptop' });
    const cells = await screen.findAllByText('danas-laptop');
    expect(cells.length).toBeGreaterThan(1);
    const row = cells[0]!.closest('tr') as HTMLElement;
    expect(within(row).getByRole('img', { name: 'Managed device' })).toBeInTheDocument();
    fireEvent.click(row);
    const why = await screen.findByRole('group', { name: /^Why / });
    expect(await within(why).findByRole('link', { name: 'danas-laptop' })).toHaveAttribute('href', '/devices/k7q2mfa5xw3c');
    expect(why).toHaveTextContent(/danas-laptop (192\.0\.2\.57|198\.51\.100\.90) \(group default\/default\)/);
  });

  it('have no made-up address in the log while addresses are not recorded', async () => {
    // devices.recordAddress off: the server keeps 0.0.0.0, and the name.
    for (const q of mockDB().queries) if (q.client.name === 'device:danas-laptop') q.client.ip = '0.0.0.0';
    renderWithApp(<QueryLogPage />, { route: '/queries?client=device%3Adanas-laptop' });
    const row = (await screen.findAllByText('danas-laptop'))[0]!.closest('tr') as HTMLElement;
    fireEvent.click(row);
    const why = await screen.findByRole('group', { name: /^Why / });
    expect(why).toHaveTextContent(/danas-laptop \(group default\/default\)/);
    expect(document.body).not.toHaveTextContent('0.0.0.0');
  });

  it('are named in the statistics', async () => {
    renderWithApp(<DashboardPage />, { route: '/' });
    const top = await screen.findByRole('table', { name: 'Top clients' });
    const link = await within(top).findByRole('link', { name: 'danas-laptop' });
    expect(link).toHaveAttribute('href', '/queries?client=device%3Adanas-laptop');
    expect(top).not.toHaveTextContent('device:');
  });
});
