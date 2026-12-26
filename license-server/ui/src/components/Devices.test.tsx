// The managed devices of a key in the portal's pages
// (dev-docs/device-agent.md 10.1): the issue wizard and a license's Terms
// take a number for a paid key, tie it to the feature list and offer none
// for a personal key; the lists and the detail pages say what a license
// covers; an Order Form asks for the number and its fee, for which there is
// no list price and no suggestion, and says why it cannot be sent yet.
// Amounts beside the word are made with usd(SAMPLE_CENTS): they stand for no price.
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import type { ChangeBody, CreateOrderFormBody, IssueLicenseBody, LicenseDetail, OrderForm } from '@shared/api';
import { DEVICE_TERMS_GAP, defaultOrderFormTerms } from '@shared/orderForms';
import { usd } from '@shared/pricing';
import { adminMe, customerDetail, customerMe, deviceDraftOrderForm, executedOrderForm, licenseDetail, licenseSummary, myLicense, myLicenseDetail, openBusinessRequest, orderFormTerms, systemInfo, superMe, TODAY } from '../dev/fixtures';
import { devicePartCents, draftErrors, draftToTerms, feesFollowList, gapLabel, listFees, patchDraft, sectionTerms, termsToDraft } from '../lib/orderForms';
import { devicesError, devicesOf, featuresForDevices } from '../lib/validate';
import { askedInWords, PERSONAL_COVERS } from '../lib/words';
import { changeBody, narrows } from '../pages/LicensePage';
import { findSelector, pick, typeNumber } from '../test/controls';
import { renderApp } from '../test/render';

const SAMPLE_CENTS = 123;
const SAMPLE_TEXT = '1.23';

const form = (name: string) => screen.findByRole('form', { name });
const next = (f: HTMLElement) => fireEvent.click(within(f).getByRole('button', { name: 'Next' }));
const step = (f: HTMLElement, name: string) => within(f).findByRole('heading', { level: 3, name });
/** The value cell of a MetadataList or review row by its label. */
const row = (root: HTMLElement, label: string) => within(root).getByText(label).closest('dt')?.nextElementSibling;

describe('the issue wizard', () => {
  async function limits(plan: RegExp) {
    const { api } = renderApp({
      route: '/licenses?new=1',
      me: adminMe,
      handlers: {
        licensesList: () => ({ items: [], total: 0 }),
        licenseIssue: () => ({ ...licenseDetail, id: 'lic_new123' }),
        licenseGet: () => ({ ...licenseDetail, id: 'lic_new123' }),
        customerGet: () => customerDetail,
        auditList: () => ({ items: [] }),
      },
    });
    const f = await form('Issue license');
    await step(f, 'Customer');
    fireEvent.click(within(f).getByRole('radio', { name: /New customer/ }));
    fireEvent.change(within(f).getByRole('textbox', { name: /Customer name/ }), { target: { value: 'Example GmbH' } });
    next(f);
    await step(f, 'Plan and limits');
    fireEvent.click(within(f).getByRole('radio', { name: plan }));
    return { api, f };
  }
  async function sign(f: HTMLElement) {
    next(f);
    await step(f, 'Term');
    next(f);
    await step(f, 'Review');
  }

  test('a number for a paid key: typed, put into the feature list, reviewed and posted', async () => {
    const { api, f } = await limits(/^Business/);
    const field = within(f).getByRole('spinbutton', { name: /Managed devices/ });
    expect(field).toHaveValue('');
    fireEvent.click(within(f).getByRole('radio', { name: /Only these features/ }));
    fireEvent.click(within(f).getByRole('checkbox', { name: /^Single sign-on/ }));
    typeNumber(field, '2500');
    expect(await within(f).findByText(/Managed devices was added to the features below/)).toBeInTheDocument();
    expect(within(f).getByRole('checkbox', { name: /^Managed devices/ })).toBeChecked();
    // Taking it off again leaves a number no node would honor: refused here as on the server.
    fireEvent.click(within(f).getByRole('checkbox', { name: /^Managed devices/ }));
    next(f);
    expect((await within(f).findAllByText(/Managed devices is not among the features/)).length).toBeGreaterThan(0);
    fireEvent.click(within(f).getByRole('checkbox', { name: /^Managed devices/ }));
    await sign(f);
    expect(row(f, 'Managed devices')).toHaveTextContent('Up to 2,500');
    fireEvent.click(within(f).getByRole('button', { name: 'Sign and issue' }));
    await waitFor(() => expect(api.callsTo('licenseIssue')).toHaveLength(1));
    const body = api.callsTo('licenseIssue')[0]?.body as IssueLicenseBody;
    expect(body.devices).toBe(2500);
    expect([...(body.features ?? [])].sort()).toEqual(['devices', 'oidc']);
    await waitFor(() => expect(window.location.pathname).toBe('/licenses/lic_new123'));
  });

  test('the choice of features says that managed devices need a number, except for a personal key', async () => {
    const { f } = await limits(/^Business/);
    // Under both choices: all features, and only these.
    expect(within(f).getAllByText(/Managed devices need a device number\./)).toHaveLength(2);
    fireEvent.click(within(f).getByRole('radio', { name: /^Personal/ }));
    expect(within(f).queryByText(/Managed devices need a device number\./)).not.toBeInTheDocument();
  });

  test('left empty, the key names no devices and the review says so', async () => {
    const { api, f } = await limits(/^Business/);
    await sign(f);
    expect(row(f, 'Managed devices')).toHaveTextContent('None');
    fireEvent.click(within(f).getByRole('button', { name: 'Sign and issue' }));
    await waitFor(() => expect(api.callsTo('licenseIssue')).toHaveLength(1));
    expect(api.callsTo('licenseIssue')[0]?.body).not.toHaveProperty('devices');
    await waitFor(() => expect(window.location.pathname).toBe('/licenses/lic_new123'));
  });

  test('a personal key gets no field, only its fixed number, and drops one typed before', async () => {
    const { api, f } = await limits(/^Business/);
    typeNumber(within(f).getByRole('spinbutton', { name: /Managed devices/ }), '40');
    fireEvent.click(within(f).getByRole('radio', { name: /^Personal/ }));
    expect(within(f).queryByRole('spinbutton', { name: /Managed devices/ })).not.toBeInTheDocument();
    expect(within(f).getByText(/Up to 100 \(included\)\. A personal key carries no device number\./)).toBeInTheDocument();
    // Back on a paid plan the field is empty again.
    fireEvent.click(within(f).getByRole('radio', { name: /^Business/ }));
    expect(within(f).getByRole('spinbutton', { name: /Managed devices/ })).toHaveValue('');
    fireEvent.click(within(f).getByRole('radio', { name: /^Personal/ }));
    await sign(f);
    expect(row(f, 'Managed devices')).toHaveTextContent('Up to 100 (included)');
    fireEvent.click(within(f).getByRole('button', { name: 'Sign and issue' }));
    await waitFor(() => expect(api.callsTo('licenseIssue')).toHaveLength(1));
    expect(api.callsTo('licenseIssue')[0]?.body).toMatchObject({ plan: 'personal' });
    expect(api.callsTo('licenseIssue')[0]?.body).not.toHaveProperty('devices');
    await waitFor(() => expect(window.location.pathname).toBe('/licenses/lic_new123'));
  });

  test('an executed Order Form fills the number in', async () => {
    const f = { ...executedOrderForm, devices: 40, terms: { ...executedOrderForm.terms, devices: 40, perDeviceFeeCents: SAMPLE_CENTS } };
    renderApp({ route: `/orders/${f.id}`, me: adminMe, handlers: { orderFormGet: () => f, auditList: () => ({ items: [] }), customerGet: () => customerDetail } });
    fireEvent.click(await screen.findByRole('button', { name: 'Issue license' }));
    const wizard = await form('Issue license');
    next(wizard);
    await step(wizard, 'Plan and limits');
    expect(within(wizard).getByRole('spinbutton', { name: /Managed devices/ })).toHaveValue('40');
  });
});

describe('the lists', () => {
  test('with the Devices column, the expiry still shows in a window 1360 pixels wide', async () => {
    // What the shell leaves for a table in such a window, measured in Chromium. Wider, it scrolls and cuts the last column off.
    const ROOM = 1067;
    const width = async () => Number.parseInt((await screen.findByRole('columnheader', { name: 'Expires (UTC)' })).closest('table')!.style.minWidth, 10);
    const all = renderApp({ route: '/licenses', me: adminMe, handlers: { licensesList: () => ({ items: [licenseSummary], total: 1 }) } });
    expect(await width()).toBeLessThanOrEqual(ROOM);
    all.unmount();
    renderApp({ route: '/my/licenses', me: customerMe, handlers: { myLicenses: () => ({ items: [myLicense] }) } });
    expect(await width()).toBeLessThanOrEqual(ROOM);
  });
});

describe('a license', () => {
  function licensePage(l: LicenseDetail) {
    return renderApp({ route: `/licenses/${l.id}`, me: adminMe, handlers: { licenseGet: () => l, licenseChange: () => l, customerGet: () => customerDetail, auditList: () => ({ items: [] }) } });
  }
  const terms = () => screen.findByRole('region', { name: 'Terms' });

  test('Terms: the number is changed, added with its feature, and removed with null', async () => {
    const { api } = licensePage({ ...licenseDetail, devices: null });
    const panel = await terms();
    expect(row(panel, 'Managed devices')).toHaveTextContent('None');
    fireEvent.click(within(panel).getByRole('button', { name: 'Edit terms' }));
    typeNumber(within(panel).getByRole('spinbutton', { name: /Managed devices/ }), '40');
    fireEvent.click(within(panel).getByRole('button', { name: 'Sign new key' }));
    await waitFor(() => expect(api.callsTo('licenseChange')).toHaveLength(1));
    const body = api.callsTo('licenseChange')[0]?.body as ChangeBody;
    expect(Object.keys(body).sort()).toEqual(['devices', 'features']);
    expect(body.devices).toBe(40);
    expect([...(body.features ?? [])].sort()).toEqual(['devices', 'oidc', 'rbac']);
  });

  test('Terms: emptied it is null, and the page warns that installed keys keep theirs', async () => {
    const { api } = licensePage({ ...licenseDetail, devices: 40, features: null });
    const panel = await terms();
    expect(row(panel, 'Managed devices')).toHaveTextContent('Up to 40');
    fireEvent.click(within(panel).getByRole('button', { name: 'Edit terms' }));
    const field = within(panel).getByRole('spinbutton', { name: /Managed devices/ });
    expect(field).toHaveValue('40');
    expect(within(panel).queryByText('Narrowing takes effect late')).not.toBeInTheDocument();
    typeNumber(field, '');
    expect(await within(panel).findByText('Narrowing takes effect late')).toBeInTheDocument();
    fireEvent.click(within(panel).getByRole('button', { name: 'Sign new key' }));
    await waitFor(() => expect(api.callsTo('licenseChange')).toHaveLength(1));
    expect(api.callsTo('licenseChange')[0]?.body).toEqual({ devices: null });
  });

  test('Terms of a personal license offer no number, and moving one to Personal clears it', async () => {
    const personal = licensePage({ ...licenseDetail, plan: 'personal', nodes: 3, devices: null, features: null });
    let panel = await terms();
    expect(row(panel, 'Managed devices')).toHaveTextContent('Up to 100 (included)');
    fireEvent.click(within(panel).getByRole('button', { name: 'Edit terms' }));
    expect(within(panel).getByRole('spinbutton', { name: /Nodes/ })).toBeInTheDocument();
    expect(within(panel).queryByRole('spinbutton', { name: /Managed devices/ })).not.toBeInTheDocument();
    personal.unmount();

    const { api } = licensePage({ ...licenseDetail, nodes: 3, devices: 40, features: null });
    panel = await terms();
    fireEvent.click(within(panel).getByRole('button', { name: 'Edit terms' }));
    pick(await findSelector(/^Plan/, panel), /^Personal/);
    await waitFor(() => expect(within(panel).queryByRole('spinbutton', { name: /Managed devices/ })).not.toBeInTheDocument());
    fireEvent.click(within(panel).getByRole('button', { name: 'Sign new key' }));
    await waitFor(() => expect(api.callsTo('licenseChange')).toHaveLength(1));
    expect(api.callsTo('licenseChange')[0]?.body).toEqual({ plan: 'personal', devices: null });
  });

  test('the change body and the warning follow what a key covers, not the number alone', () => {
    const l = { ...licenseDetail, devices: 40, features: null };
    const d = { licensee: l.licensee, plan: l.plan, nodes: String(l.nodes), devices: '40', features: null, featuresTouched: false, customer: null };
    expect(changeBody(l, d)).toEqual({});
    expect(narrows(l, d)).toBe(false);
    expect(narrows(l, { ...d, devices: '39' })).toBe(true);
    expect(narrows(l, { ...d, devices: '41' })).toBe(false);
    // A number the feature list does not back covered nothing, so taking it away narrows nothing.
    const odd = { ...l, features: ['oidc'] };
    expect(narrows(odd, { ...d, devices: '' })).toBe(false);
  });

  test('the lists show what each license covers', async () => {
    const admin = renderApp({
      route: '/licenses',
      me: adminMe,
      handlers: {
        licensesList: () => ({
          items: [
            { ...licenseSummary, id: 'lic_a', plan: 'personal', nodes: 3, features: null, devices: null },
            { ...licenseSummary, id: 'lic_b', features: null, devices: 2500 },
            { ...licenseSummary, id: 'lic_c', devices: null },
          ],
          total: 3,
        }),
      },
    });
    const cells = async () => {
      const table = await screen.findByRole('table');
      const at = within(table).getAllByRole('columnheader').findIndex((h) => h.textContent === 'Devices');
      return within(table).getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('cell')[at]?.textContent);
    };
    expect(await cells()).toEqual(['100', '2,500', '–']);
    admin.unmount();
    renderApp({ route: '/my/licenses', me: customerMe, handlers: { myLicenses: () => ({ items: [myLicense, { ...myLicense, id: 'lic_b', plan: 'enterprise', devices: 40 }] }), myRequests: () => ({ items: [] }), myOrderForms: () => ({ items: [] }) } });
    expect(await cells()).toEqual(['100', '40']);
  });

  test('the customer reads it on the license page, with the dashboard as a place for the key', async () => {
    renderApp({ route: '/my/licenses/lic_example12', me: customerMe, handlers: { myLicense: () => myLicenseDetail } });
    const facts = await screen.findByRole('region', { name: 'License' });
    expect(row(facts, 'Managed devices')).toHaveTextContent('Up to 100 (included)');
    expect(screen.getByRole('region', { name: 'Add the key to kudurru' })).toHaveTextContent('Where the License page of your kudurru dashboard has a field for the key, an administrator can paste the key there instead.');
  });

  test('System names both numbers of the policy', async () => {
    renderApp({ route: '/system', me: superMe, handlers: { system: () => systemInfo } });
    const policy = await screen.findByRole('region', { name: 'Policy' });
    expect(row(policy, 'Personal key')).toHaveTextContent('3 nodes, 100 managed devices, 365 days');
    expect(row(policy, 'Most managed devices')).toHaveTextContent('100,000');
  });
});

describe('an Order Form with managed devices', () => {
  function orderPage(f: OrderForm) {
    return renderApp({ route: `/orders/${f.id}`, me: adminMe, handlers: { orderFormGet: () => f, orderFormUpdate: () => f, auditList: () => ({ items: [] }), customerGet: () => customerDetail } });
  }

  test('the draft says what is missing: the fee, then the published terms', async () => {
    const first = orderPage(deviceDraftOrderForm);
    let gaps = await screen.findByTestId('order-form-gaps');
    expect(within(gaps).getByText('Device fee')).toBeInTheDocument();
    expect(within(gaps).getByText(DEVICE_TERMS_GAP)).toBeInTheDocument();
    expect(screen.getByText('Fill in what is still missing:')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Send' })).toHaveAttribute('aria-disabled', 'true');
    expect(row(screen.getByRole('region', { name: 'Plan and scope' }), 'Licensed Devices')).toHaveTextContent('40 enrolled at one time');
    expect(row(screen.getByRole('region', { name: 'Term and fees' }), 'Fees')).toHaveTextContent('Device fee not entered yet');
    first.unmount();

    orderPage({ ...deviceDraftOrderForm, terms: { ...deviceDraftOrderForm.terms, perDeviceFeeCents: SAMPLE_CENTS }, gaps: ['terms.devices'] });
    gaps = await screen.findByTestId('order-form-gaps');
    expect(within(gaps).queryByText('Device fee')).not.toBeInTheDocument();
    expect(within(gaps).getByText(DEVICE_TERMS_GAP)).toBeInTheDocument();
    expect(screen.queryByText('Fill in what is still missing:')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Send' })).toHaveAttribute('aria-disabled', 'true');
  });

  test('the fee field: only with devices, empty, without an amount in it, under it or beside it', async () => {
    const { api } = orderPage(deviceDraftOrderForm);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Term and fees' }));
    const section = screen.getByRole('region', { name: 'Term and fees' });
    const fee = within(section).getByRole('textbox', { name: 'Device fee' });
    expect(fee).toHaveValue('');
    expect(fee).not.toHaveAttribute('placeholder');
    expect(within(section).getByText('US dollars per device a year. There is no list price: enter the agreed fee.')).toBeInTheDocument();
    fireEvent.change(fee, { target: { value: SAMPLE_TEXT } });
    // The sum is shown beside the annual fee, which stays as it was typed.
    const annual = within(section).getByRole('textbox', { name: /^Annual fee/ });
    const list = defaultOrderFormTerms({ edition: 'enterprise', nodes: 10, customerLegalName: '', contact: null, today: TODAY }).annualFeeCents;
    expect(annual).toHaveValue((list / 100).toFixed(2));
    const sum = usd(list + 40 * SAMPLE_CENTS);
    expect(within(section).getByText(new RegExp(`Platform fee \\+ nodes × Node fee \\+ devices × Device fee is \\${sum.replace('.', '\\.')}\\.`))).toBeInTheDocument();
    // "Use the price list" now knows the device part.
    fireEvent.click(within(section).getByRole('button', { name: 'Use the price list' }));
    expect(annual).toHaveValue(((list + 40 * SAMPLE_CENTS) / 100).toFixed(2));
    fireEvent.click(within(section).getByRole('button', { name: 'Save Term and fees' }));
    await waitFor(() => expect(api.callsTo('orderFormUpdate')).toHaveLength(1));
    expect((api.callsTo('orderFormUpdate')[0]?.body as { terms: unknown }).terms).toMatchObject({ perDeviceFeeCents: SAMPLE_CENTS, annualFeeCents: list + 40 * SAMPLE_CENTS });
  });

  test('without devices there is no fee field', async () => {
    orderPage({ ...deviceDraftOrderForm, devices: 0, terms: orderFormTerms, gaps: [] });
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Term and fees' }));
    expect(within(screen.getByRole('region', { name: 'Term and fees' })).queryByRole('textbox', { name: 'Device fee' })).not.toBeInTheDocument();
  });

  test('taking the devices away takes their fee along, in one save', async () => {
    const { api } = orderPage({ ...deviceDraftOrderForm, terms: { ...deviceDraftOrderForm.terms, perDeviceFeeCents: SAMPLE_CENTS } });
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Plan and scope' }));
    const section = screen.getByRole('region', { name: 'Plan and scope' });
    typeNumber(within(section).getByRole('spinbutton', { name: 'Licensed Devices' }), '0');
    fireEvent.click(within(section).getByRole('button', { name: 'Save Plan and scope' }));
    await waitFor(() => expect(api.callsTo('orderFormUpdate')).toHaveLength(1));
    expect((api.callsTo('orderFormUpdate')[0]?.body as { terms: unknown }).terms).toMatchObject({ devices: 0, perDeviceFeeCents: null });
  });

  test('the wizard takes the number from the business request and drafts without a fee', async () => {
    const { api } = renderApp({
      route: '/requests?tab=business',
      me: adminMe,
      handlers: {
        businessRequestsList: () => ({ items: [{ ...openBusinessRequest, edition: 'core' }] }),
        orderFormCreate: () => ({ ...deviceDraftOrderForm, id: 'ord_new1' }),
        orderFormGet: () => ({ ...deviceDraftOrderForm, id: 'ord_new1' }),
        auditList: () => ({ items: [] }),
      },
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Draft an Order Form for Example GmbH' }));
    const f = await form('New Order Form');
    await step(f, 'Customer');
    next(f);
    await step(f, 'Contacts and parties');
    next(f);
    await step(f, 'Plan and scope');
    expect(within(f).getByRole('spinbutton', { name: 'Licensed Devices' })).toHaveValue('40');
    // Commercial Core has no modules by default; the devices name theirs.
    expect(within(f).getByRole('radio', { name: /^Named modules/ })).toBeChecked();
    expect(within(f).getByRole('checkbox', { name: /^Managed devices/ })).toBeChecked();
    next(f);
    await step(f, 'Term and fees');
    expect(within(f).getByRole('textbox', { name: 'Device fee' })).toHaveValue('');
    expect(within(f).getByText(/The price list alone: enter the device fee/)).toBeInTheDocument();
    next(f);
    await step(f, 'Legal terms');
    next(f);
    await step(f, 'Review');
    expect(within(f).getByText('Example GmbH (ada@example.org): Commercial Core, 12 nodes, 40 managed devices.')).toBeInTheDocument();
    expect(within(f).getByText(/Device fee, Published device terms/)).toBeInTheDocument();
    expect(within(f).getByText(DEVICE_TERMS_GAP)).toBeInTheDocument();
    fireEvent.click(within(f).getByRole('button', { name: 'Create draft' }));
    await waitFor(() => expect(api.callsTo('orderFormCreate')).toHaveLength(1));
    expect((api.callsTo('orderFormCreate')[0]?.body as CreateOrderFormBody).terms).toMatchObject({ devices: 40, perDeviceFeeCents: null, modules: 'named', namedModules: ['devices'] });
    await waitFor(() => expect(window.location.pathname).toBe('/orders/ord_new1'));
  });
});

describe('the rules behind the fields', () => {
  test('devicesError: empty is none, a number and its feature go together, nothing for a personal key', () => {
    expect(devicesError('', 'business', null)).toBeNull();
    expect(devicesError('', 'business', ['oidc'])).toBeNull();
    expect(devicesError('', 'business', ['devices'])).toMatch(/Enter how many devices/);
    expect(devicesError('40', 'business', ['oidc'])).toMatch(/not among the features/);
    expect(devicesError('40', 'business', ['devices'])).toBeNull();
    for (const bad of ['0', '100001', '1.5', 'x']) expect(devicesError(bad, 'enterprise', null)).not.toBeNull();
    expect(devicesError('250', 'personal', null)).toBeNull();
    expect(devicesOf('250', 'personal')).toBeNull();
    expect(devicesOf(' 250 ', 'trial')).toBe(250);
    expect(featuresForDevices(['oidc'], '1')).toEqual(['oidc', 'devices']);
    expect(featuresForDevices(null, '1')).toBeNull();
    expect(featuresForDevices(['oidc'], '')).toEqual(['oidc']);
  });

  test('the words', () => {
    expect(PERSONAL_COVERS).toBe('3 nodes and 100 managed devices');
    expect(askedInWords({ edition: 'core', nodes: 1, devices: 1 })).toBe('Commercial Core, 1 node, 1 managed device');
    expect(askedInWords({ edition: 'enterprise', nodes: 2, devices: 0 })).toBe('Enterprise, 2 nodes, no managed devices');
    expect(askedInWords({ edition: 'enterprise', nodes: 2, devices: null })).toBe('Enterprise, 2 nodes');
    expect(gapLabel('terms.devices')).toBe('Published device terms');
    expect(gapLabel('terms.perDeviceFeeCents')).toBe('Device fee');
  });

  const draft = (over: Partial<typeof orderFormTerms> = {}) => termsToDraft({ ...orderFormTerms, ...over });

  test('a draft keeps an empty fee empty and a typed 0.00 a fee', () => {
    const d = draft({ devices: 40 });
    expect(d.perDeviceFee).toBe('');
    expect(draftToTerms(d).perDeviceFeeCents).toBeNull();
    expect(draftErrors(d)).toEqual({});
    expect(draftToTerms({ ...d, perDeviceFee: '0.00' }).perDeviceFeeCents).toBe(0);
    expect(draftErrors({ ...d, perDeviceFee: 'some' }).perDeviceFeeCents).toBeDefined();
    expect(draftErrors({ ...d, devices: '100001' }).devices).toBeDefined();
    expect(termsToDraft(draftToTerms({ ...d, perDeviceFee: SAMPLE_TEXT }))).toEqual({ ...d, perDeviceFee: SAMPLE_TEXT });
    // The fee of a form that has no devices any more is gone, whatever is still typed.
    expect(draftToTerms({ ...d, devices: '0', perDeviceFee: SAMPLE_TEXT }).perDeviceFeeCents).toBeNull();
    expect(sectionTerms({ ...d, devices: '40' }, 'plan')).not.toHaveProperty('perDeviceFeeCents');
  });

  test('the price list never prices them: their part comes from the typed fee alone', () => {
    const plain = listFees(draft())!;
    expect(listFees(draft({ devices: 40 }))).toEqual({ platformFee: plain.platformFee, perNodeFee: plain.perNodeFee });
    expect(devicePartCents({ devices: '40', perDeviceFee: '' })).toBeNull();
    expect(devicePartCents({ devices: '40', perDeviceFee: SAMPLE_TEXT })).toBe(40 * SAMPLE_CENTS);
    expect(devicePartCents({ devices: '0', perDeviceFee: SAMPLE_TEXT })).toBe(0);

    // Fees that are the list's follow the devices while they are typed, key by key; an agreed one does not.
    let d = draft();
    const base = Number(d.annualFee) * 100;
    for (const patch of [{ devices: '4' }, { devices: '40' }, { perDeviceFee: '1' }, { perDeviceFee: '1.' }, { perDeviceFee: '1.2' }, { perDeviceFee: SAMPLE_TEXT }]) {
      expect(feesFollowList(d)).toBe(true);
      d = patchDraft(d, patch, { followList: true });
    }
    expect(Math.round(Number(d.annualFee) * 100)).toBe(base + 40 * SAMPLE_CENTS);
    const agreed = patchDraft({ ...d, annualFee: '5000.00' }, { devices: '50' }, { followList: true });
    expect(agreed.annualFee).toBe('5000.00');
  });

  test('a number names its module, 0 takes it away, and the edition keeps both valid', () => {
    const core = draft({ edition: 'core', modules: 'none' });
    const some = patchDraft(core, { devices: '40' });
    expect(some).toMatchObject({ modules: 'named', namedModules: ['devices'] });
    expect(patchDraft(some, { devices: '' })).toMatchObject({ namedModules: ['devices'] });
    expect(patchDraft(some, { devices: '0' })).toMatchObject({ modules: 'none', namedModules: [] });
    expect(patchDraft(draft({ modules: 'named', namedModules: ['oidc'] }), { devices: '1' }).namedModules).toEqual(['oidc', 'devices']);
    expect(patchDraft(draft({ devices: 40 }), { edition: 'core' })).toMatchObject({ modules: 'named', namedModules: ['devices'] });
    expect(patchDraft(draft({ devices: 40 }), { nodes: '7' }).modules).toBe('all');
  });
});
