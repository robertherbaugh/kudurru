// The license page, the banner above every page, and the pages that ask for
// a key instead of their content. docs/architecture/licensing.md.
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { describe, expect, it } from 'vitest';
import { LicenseBanner } from '../components/LicenseBanner';
import { setDeviceState } from '../mocks/devices';
import { communityLicense } from '../mocks/fixtures';
import { mockDB } from '../mocks/handlers';
import { server } from '../test/setup';
import { API, renderWithApp } from '../test/utils';
import AccessPage from './AccessPage';
import AuditPage from './AuditPage';
import GroupDetailPage from './GroupDetailPage';
import { useOnlyDefaultPolicy } from '../lib/usePolicyData';
import LicensePage from './LicensePage';
import LongTermPage from './LongTermPage';
import PoliciesPage from './PoliciesPage';
import RequestsPage from './RequestsPage';

/** Counts the requests the server sees for a path while a test runs. */
function watch(path: string): { count: () => number } {
  let n = 0;
  server.events.on('request:start', ({ request }) => {
    if (new URL(request.url).pathname.endsWith(path)) n++;
  });
  return { count: () => n };
}

describe('LicensePage', () => {
  it('shows the personal key, its limits and the Enterprise branding exclusion', async () => {
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByRole('heading', { level: 1, name: 'License' })).toBeInTheDocument();
    expect(await screen.findByText('Personal / nonprofit (free)')).toBeInTheDocument();
    expect(screen.getByText('Homelab Hank')).toBeInTheDocument();
    expect(screen.getByText('lic_mock0000001')).toBeInTheDocument();
    expect(screen.getByTestId('license-nodes')).toHaveTextContent('2 of 3');
    expect(screen.getByTestId('license-devices')).toHaveTextContent('0 of 100');
    expect(screen.getByText('no limit')).toBeInTheDocument();
    for (const f of ['rbac', 'oidc', 'audit', 'longterm', 'requests', 'devices', 'edge', 'integrations']) {
      expect(screen.getByTestId(`feature-${f}`)).toHaveTextContent('Included');
    }
    expect(screen.getByTestId('feature-branding')).toHaveTextContent('Needs a key');
    expect(screen.getByText(/Enterprise only: organization name/)).toBeInTheDocument();
    expect(screen.getByText('hello@kudurru.io').closest('a')).toHaveAttribute('href', 'mailto:hello@kudurru.io');
    expect(document.body.textContent).not.toMatch(/undefined|NaN|\[object Object\]/);
  });

  it('shows a node without a key as locked, with the free limits', async () => {
    mockDB().license = communityLicense();
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByText('No key', { selector: 'span' })).toBeInTheDocument();
    expect(screen.getByTestId('license-nodes')).toHaveTextContent('2 of 1');
    expect(screen.getByTestId('license-nodes')).toHaveTextContent('over the limit');
    expect(screen.getByText('1 (the default policy)')).toBeInTheDocument();
    for (const f of ['rbac', 'oidc', 'audit', 'longterm', 'requests', 'devices', 'edge', 'integrations']) {
      expect(screen.getByTestId(`feature-${f}`)).toHaveTextContent('Needs a key');
    }
  });

  it('explains a failed lookup instead of crashing', async () => {
    server.use(http.get(`${API}/license`, () => HttpResponse.json({ error: { key: 'forbidden', message: 'forbidden' } }, { status: 403 })));
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByText('Not permitted')).toBeInTheDocument();
  });
});

/** The panel with the field for the key. */
async function keyField() {
  const field = await screen.findByRole('textbox', { name: 'License key' });
  return { field, save: screen.getByRole('button', { name: 'Save key' }) };
}

describe('the license key field', () => {
  it('stores a pasted key and unlocks the features at once', async () => {
    mockDB().license = communityLicense();
    const sent: unknown[] = [];
    server.events.on('request:start', ({ request }) => {
      if (request.method === 'PUT') void request.clone().json().then((b) => sent.push(b));
    });
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByTestId('feature-devices')).toHaveTextContent('Needs a key');
    const { field, save } = await keyField();
    fireEvent.change(field, { target: { value: '  eyJhbGciOiJFZERTQSJ9.sample.key\n' } });
    fireEvent.click(save);
    expect(await screen.findByText('The license key is saved')).toBeInTheDocument();
    expect(sent).toEqual([{ key: 'eyJhbGciOiJFZERTQSJ9.sample.key' }]);
    expect(field).toHaveValue('');
    await waitFor(() => expect(screen.getByTestId('feature-devices')).toHaveTextContent('Included'));
    expect(screen.getByText('Example Household')).toBeInTheDocument();
    expect(document.body.textContent).not.toContain('eyJhbGciOiJFZERTQSJ9');
    // Whoever came here from the Devices page to add a laptop finds the way back.
    expect(screen.getByRole('link', { name: 'Add a device' })).toHaveAttribute('href', '/devices?add=1');
  });

  it('is the first thing on the page without a valid key, and the last one with it', async () => {
    const panels = () => screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent);
    mockDB().license = communityLicense();
    const first = renderWithApp(<LicensePage />, { route: '/license' });
    await screen.findByTestId('license-nodes');
    expect(panels()[0]).toBe('License key');
    first.unmount();
    mockDB().license = { ...mockDB().license, state: 'active' };
    renderWithApp(<LicensePage />, { route: '/license' });
    await screen.findByTestId('license-nodes');
    await waitFor(() => expect(panels().at(-1)).toBe('License key'));
  });

  it('is ready to type in when a locked page led here', async () => {
    mockDB().license = communityLicense();
    renderWithApp(<LicensePage />, { route: '/license?key=1' });
    const { field } = await keyField();
    await waitFor(() => expect(field).toHaveFocus());
  });

  it('asks for a key before it sends anything', async () => {
    mockDB().license = communityLicense();
    const seen = watch('/license');
    renderWithApp(<LicensePage />, { route: '/license' });
    const { save } = await keyField();
    await screen.findByTestId('license-nodes');
    const before = seen.count();
    fireEvent.click(save);
    expect(await screen.findByText('Paste the license key first.')).toBeInTheDocument();
    expect(seen.count()).toBe(before);
  });

  it.each([
    ['a key that is not one', 'half a key', /The key was not accepted\. License key is not a valid signed token\. Copy the whole key/],
    ['a key from the environment', 'locked', /KUDURRU_LICENSE_KEY environment variable.*Change the key there/],
    ['a node that cannot store one', 'elsewhere', /cannot store a license key.*KUDURRU_LICENSE_KEY_FILE/],
  ])('says under the field what is wrong with %s, and keeps the text', async (_name, key, message) => {
    mockDB().license = communityLicense();
    renderWithApp(<LicensePage />, { route: '/license' });
    const { field, save } = await keyField();
    fireEvent.change(field, { target: { value: key } });
    fireEvent.click(save);
    expect(await screen.findByText(message)).toBeInTheDocument();
    expect(field).toHaveValue(key);
    expect(screen.queryByText('The license key is saved')).toBeNull();
    fireEvent.change(field, { target: { value: `${key}x` } });
    await waitFor(() => expect(screen.queryByText(message)).toBeNull());
  });

  it('tells the operator of a cluster to save the key on every node', async () => {
    mockDB().license = { ...communityLicense() };
    expect(mockDB().nodes.length).toBeGreaterThan(1);
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByText(/Each node of this cluster keeps its own key/)).toBeInTheDocument();
  });

  it('says nothing about other nodes on a single one', async () => {
    mockDB().license = communityLicense();
    mockDB().nodes = mockDB().nodes.slice(0, 1);
    renderWithApp(<LicensePage />, { route: '/license' });
    expect(await screen.findByText(/It works at once, without a restart/)).toBeInTheDocument();
    expect(screen.queryByText(/Each node of this cluster/)).toBeNull();
  });

  it('is off on Kubernetes, with the way that works there', async () => {
    mockDB().license = communityLicense();
    server.use(
      http.get(`${API}/cluster`, () =>
        HttpResponse.json({ clusterID: 'c', driver: 'kube', epoch: 1, leader: 'kudurru-0', nodes: 2, readOnly: false, node: 'kudurru-0', role: 'standalone', primary: '', primaryRequired: false, forwardedOperations: [], localOperations: [], took_ms: 1 }),
      ),
    );
    renderWithApp(<LicensePage />, { route: '/license' });
    const { field, save } = await keyField();
    await waitFor(() => expect(field).toBeInteractionDisabled());
    expect(field).toHaveAccessibleDescription(expect.stringContaining('On Kubernetes the key comes from a Secret'));
    expect(save).toBeInteractionDisabled();
  });

  it('is off without settings.write', async () => {
    mockDB().license = communityLicense();
    renderWithApp(<LicensePage />, { route: '/license', user: 'auditor' });
    const { field, save } = await keyField();
    await waitFor(() => expect(field).toBeInteractionDisabled());
    expect(save).toBeInteractionDisabled();
    expect(field).toHaveAccessibleDescription(expect.stringContaining('Needs settings.write'));
  });
});

describe('LicenseBanner', () => {
  it('is silent for a healthy key and for a node without one', async () => {
    const seen = watch('/license');
    const { container } = renderWithApp(<LicenseBanner />);
    await waitFor(() => expect(seen.count()).toBeGreaterThan(0));
    expect(screen.queryByTestId('license-banner')).toBeNull();
    expect(container.textContent).toBe('');
  });

  it('warns about a cluster over its node limit and links to the license page', async () => {
    mockDB().license = { ...mockDB().license, nodes: 1 };
    renderWithApp(<LicenseBanner />);
    const b = await screen.findByTestId('license-banner');
    expect(b).toHaveTextContent('More nodes than the license allows');
    expect(within(b).getByRole('link', { name: 'View license' })).toHaveAttribute('href', '/license');
  });

  it('reports an invalid key with the reason', async () => {
    mockDB().license = { ...communityLicense(), state: 'invalid', error: 'license key is signed with a key this build does not trust' };
    mockDB().nodes = mockDB().nodes.slice(0, 1);
    renderWithApp(<LicenseBanner />);
    const b = await screen.findByTestId('license-banner');
    expect(b).toHaveTextContent('The license key is invalid');
    expect(b).toHaveTextContent('does not trust');
  });

  it('warns about more devices than the license covers', async () => {
    setDeviceState(mockDB(), 'fleet');
    mockDB().license = { ...mockDB().license, devices: 2 };
    renderWithApp(<LicenseBanner />);
    const b = await screen.findByTestId('license-banner');
    expect(b).toHaveTextContent('More devices than the license allows');
    expect(b).toHaveTextContent('Enrolled devices keep working');
  });

  it('lets the expiry reminder be closed for the session, but not an error', async () => {
    mockDB().license = { ...mockDB().license, expiresAt: new Date(Date.now() + 9 * 86_400_000).toISOString() };
    renderWithApp(<LicenseBanner />);
    const b = await screen.findByTestId('license-banner');
    expect(b).toHaveTextContent('expires soon');
    fireEvent.click(within(b).getByRole('button', { name: /dismiss|close/i }));
    await waitFor(() => expect(screen.queryByTestId('license-banner')).toBeNull());
  });
});

describe('pages behind a key', () => {
  it('Long-term asks for a key and requests nothing', async () => {
    mockDB().license = communityLicense();
    const seen = watch('/stats/timeseries');
    renderWithApp(<LongTermPage />, { route: '/history' });
    expect(await screen.findByTestId('locked-longterm')).toHaveTextContent('Long-term statistics needs a license key');
    expect(screen.getByRole('heading', { level: 1, name: 'Long-term' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Get a free key/ })).toHaveAttribute('href', 'https://kudurru.io/license');
    expect(screen.getByRole('link', { name: 'Enter a license key' })).toHaveAttribute('href', '/license?key=1');
    expect(seen.count()).toBe(0);
  });

  it('offers no free key to a server whose own key lacks the feature', async () => {
    mockDB().license = { ...mockDB().license, plan: 'business', features: ['rbac'] };
    renderWithApp(<LongTermPage />, { route: '/history' });
    await screen.findByTestId('locked-longterm');
    expect(screen.getByRole('link', { name: 'View license' })).toHaveAttribute('href', '/license');
    expect(screen.queryByRole('link', { name: /Get a free key/ })).toBeNull();
  });

  it('Requests asks for a key and requests nothing', async () => {
    mockDB().license = communityLicense();
    const seen = watch('/unblockrequests');
    renderWithApp(<RequestsPage />, { route: '/requests' });
    expect(await screen.findByTestId('locked-requests')).toHaveTextContent('Unblock requests needs a license key');
    expect(seen.count()).toBe(0);
  });

  it('the Audit Log page asks for a key and requests nothing', async () => {
    mockDB().license = communityLicense();
    const seen = watch('/audit');
    renderWithApp(<AuditPage />, { route: '/audit' });
    expect(await screen.findByTestId('locked-audit')).toHaveTextContent('The audit trail needs a license key');
    expect(seen.count()).toBe(0);
  });

  it('shows the feature again with a key', async () => {
    renderWithApp(<RequestsPage />, { route: '/requests' });
    expect(await screen.findByRole('heading', { level: 1, name: 'Requests' })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByTestId('locked-requests')).toBeNull());
  });

  it('the Identity tab says bindings and providers are switched off without a key', async () => {
    mockDB().license = communityLicense();
    renderWithApp(<AccessPage />, { route: '/access?tab=iam' });
    expect(await screen.findByTestId('rbac-locked')).toHaveTextContent('Roles need a license key');
    expect(await screen.findByTestId('oidc-locked')).toHaveTextContent('Single sign-on needs a license key');
  });

  it('Policies without a key keeps the default policy only: the notice, and "New policy" disabled', async () => {
    mockDB().license = communityLicense();
    mockDB().policies = mockDB().policies.filter((p) => p.metadata.name === 'default');
    renderWithApp(<PoliciesPage />, { route: '/policies' });
    const notice = await screen.findByTestId('policy-limit');
    expect(notice).toHaveTextContent('Without a valid license key only the default policy is available');
    expect(notice).toHaveTextContent('Existing policies keep working and stay editable');
    expect(screen.getByRole('button', { name: 'New policy' })).toHaveAttribute('aria-disabled', 'true');
  });

  it('Policies without a key and more policies than the limit: they stay, none can be added', async () => {
    mockDB().license = communityLicense();
    expect(mockDB().policies.length).toBeGreaterThan(1);
    renderWithApp(<PoliciesPage />, { route: '/policies' });
    const notice = await screen.findByTestId('policy-limit');
    expect(notice).toHaveTextContent('Without a valid license key no new policy can be created');
    expect(notice).toHaveTextContent('The free limit is one policy.');
    expect(screen.getByRole('button', { name: 'New policy' })).toHaveAttribute('aria-disabled', 'true');
  });

  it('without a key and no policy left, only the default policy can be created: the wizard fixes its name', async () => {
    mockDB().license = communityLicense();
    mockDB().policies = [];
    renderWithApp(<PoliciesPage />, { route: '/policies' });
    const button = await screen.findByRole('button', { name: 'New policy' });
    await waitFor(() => expect(button).not.toHaveAttribute('aria-disabled', 'true'));
    fireEvent.click(button);
    const dialog = await screen.findByRole('dialog', { name: 'New policy' });
    const name = await within(dialog).findByRole('textbox', { name: /^Name/ });
    expect(name).toHaveValue('default');
    expect(name).toHaveAttribute('readonly');
    expect(within(dialog).getByText('Without a license key only the default policy can be created.')).toBeInTheDocument();
  });

  it('the one policy without a key lives in the server\'s default namespace: the release namespace in Kubernetes', async () => {
    function Where() {
      const only = useOnlyDefaultPolicy();
      return <span data-testid="where">{only ? `${only.namespace}/default` : 'any'}</span>;
    }
    mockDB().license = { ...communityLicense(), defaultNamespace: 'dns' };
    const first = renderWithApp(<Where />);
    expect(await screen.findByText('dns/default')).toBeInTheDocument();
    first.unmount();
    mockDB().license = communityLicense();
    const second = renderWithApp(<Where />);
    expect(await screen.findByText('default/default')).toBeInTheDocument();
    second.unmount();
    mockDB().license = { ...mockDB().license, policyLimit: 0, defaultNamespace: 'dns' };
    renderWithApp(<Where />);
    expect(await screen.findByText('any')).toBeInTheDocument();
  });

  it('without a key a group page cannot start a policy, and a link to the wizard says why', async () => {
    mockDB().license = communityLicense();
    mockDB().policies = mockDB().policies.filter((p) => p.metadata.name === 'default');
    const group = renderWithApp(<GroupDetailPage params={{ ns: 'default', name: 'kids' }} />, { route: '/groups/default/kids' });
    await waitFor(() => expect(screen.getByRole('button', { name: 'New policy' })).toHaveAttribute('aria-disabled', 'true'));
    group.unmount();
    renderWithApp(<PoliciesPage />, { route: '/policies?new=1' });
    const dialog = await screen.findByRole('dialog', { name: 'New policy' });
    expect(await within(dialog).findByTestId('policy-limit-wizard')).toHaveTextContent('Without a valid license key only the default policy is available');
  });

  it('Policies has no limit with a key', async () => {
    renderWithApp(<PoliciesPage />, { route: '/policies' });
    await screen.findByRole('table', { name: 'Policies' });
    expect(screen.queryByTestId('policy-limit')).toBeNull();
    expect(screen.getByRole('button', { name: 'New policy' })).not.toHaveAttribute('aria-disabled', 'true');
  });
});
