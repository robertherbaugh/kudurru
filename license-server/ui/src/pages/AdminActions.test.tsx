// The licensor's short actions: Withdraw (reason required, the
// keeps-working sentence, a destructive submit), Renew (presets counted
// from the current expiry), Add member (the invite link shown once) and
// Approve (a new person customer by default, the claims in the body; a
// renewal proposes one term after the current expiry and keeps the
// licensee). The requests list says why a request waits, what approving
// would renew and which earlier request was rejected; the wizard repeats
// the rejection before the first choice.
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import type { ApproveBody, LicenseRequest, RenewBody, WithdrawBody } from '@shared/api';
import { renderApp } from '../test/render';
import { adminMe, customerDetail, licenseDetail, openRequest, rejectedBeforeRequest, renewalRequest, superMe, withdrawnLicenseDetail } from '../dev/fixtures';
import { earlierRejectionWords } from '../lib/words';
import { approvalBounds, approvalDefaultExpiry } from '../components/ApproveRequestWizard';

const licenseHandlers = { customerGet: () => customerDetail, auditList: () => ({ items: [] }) };

test('withdraw needs a reason, says how long keys keep working and posts the body', async () => {
  const { api } = renderApp({ route: '/licenses/lic_business01', me: adminMe, handlers: { ...licenseHandlers, licenseGet: () => licenseDetail, licenseWithdraw: () => withdrawnLicenseDetail } });
  fireEvent.click(await screen.findByRole('button', { name: 'Withdraw' }));
  const dialog = await screen.findByRole('dialog', { name: 'Withdraw license' });
  expect(within(dialog).getByText('Keys already installed keep working until 2027-11-11 (UTC).')).toBeInTheDocument();
  expect(within(dialog).getByText(/It is final; to undo it, issue a new license/)).toBeInTheDocument();
  fireEvent.click(within(dialog).getByRole('button', { name: 'Withdraw license' }));
  expect((await within(dialog).findAllByText('Say why, for the record')).length).toBeGreaterThan(0);
  expect(api.callsTo('licenseWithdraw')).toHaveLength(0);
  fireEvent.change(within(dialog).getByRole('textbox', { name: /^Reason/ }), { target: { value: 'Contract ended' } });
  fireEvent.change(within(dialog).getByRole('textbox', { name: /Message to the customer/ }), { target: { value: 'Your contract ended.' } });
  fireEvent.click(within(dialog).getByRole('checkbox', { name: /Refuse new personal keys/ }));
  fireEvent.click(within(dialog).getByRole('button', { name: 'Withdraw license' }));
  await waitFor(() => expect(api.callsTo('licenseWithdraw')).toHaveLength(1));
  expect(api.callsTo('licenseWithdraw')[0]?.body as WithdrawBody).toEqual({ reason: 'Contract ended', customerMessage: 'Your contract ended.', blockPersonal: true });
});

test('renew presets count from the current expiry and post a later day', async () => {
  const { api } = renderApp({ route: '/licenses/lic_business01', me: adminMe, handlers: { ...licenseHandlers, licenseGet: () => licenseDetail, licenseRenew: () => licenseDetail } });
  fireEvent.click(await screen.findByRole('button', { name: 'Renew' }));
  const dialog = await screen.findByRole('dialog', { name: 'Renew license' });
  // Current expiry 2027-10-12 is later than today (2026-10-12): one year on is 2028-10-11.
  fireEvent.click(within(dialog).getByRole('button', { name: '1 year' }));
  expect(within(dialog).getByText(/Keeps working on nodes until 2028-11-10 \(UTC\)/)).toBeInTheDocument();
  fireEvent.click(within(dialog).getByRole('button', { name: 'Sign renewed key' }));
  await waitFor(() => expect(api.callsTo('licenseRenew')).toHaveLength(1));
  expect(api.callsTo('licenseRenew')[0]?.body as RenewBody).toEqual({ expiresOn: '2028-10-11' });
});

test('adding a member shows the invite link once', async () => {
  const { api } = renderApp({
    route: '/customers/cus_acme',
    me: adminMe,
    handlers: {
      customerGet: () => customerDetail,
      auditList: () => ({ items: [] }),
      memberAdd: () => ({ member: { ...customerDetail.members[0], email: 'new@acme.example', status: 'invited', user: null }, inviteUrl: 'https://portal.example/invites/secret-token' }),
    },
  });
  fireEvent.click(await screen.findByRole('button', { name: 'Add member' }));
  const dialog = await screen.findByRole('dialog', { name: 'Add a member' });
  fireEvent.change(within(dialog).getByRole('textbox', { name: /Email/ }), { target: { value: 'new@acme.example' } });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Add member' }));
  expect(await within(dialog).findByText('https://portal.example/invites/secret-token')).toBeInTheDocument();
  expect(within(dialog).getByText(/shown only once/)).toBeInTheDocument();
  expect(api.callsTo('memberAdd')[0]?.body).toEqual({ email: 'new@acme.example' });
});

test('approving a request defaults to a new person customer and posts the claims', async () => {
  const { api } = renderApp({
    route: '/requests',
    me: superMe,
    handlers: { requestsList: () => ({ items: [openRequest] }), requestApprove: () => ({ request: { ...openRequest, status: 'approved' }, license: licenseDetail }) },
  });
  fireEvent.click(await screen.findByRole('button', { name: 'Approve the request of Grace Hopper' }));
  const form = await screen.findByRole('form', { name: 'Approve request' });
  expect(within(form).getByRole('radio', { name: /New person customer/ })).toBeChecked();
  fireEvent.click(within(form).getByRole('button', { name: 'Next' }));
  await within(form).findByRole('heading', { level: 3, name: 'Key' });
  expect(within(form).getByRole('textbox', { name: /Licensee/ })).toHaveValue('Grace Hopper');
  fireEvent.click(within(form).getByRole('button', { name: 'Next' }));
  await within(form).findByRole('heading', { level: 3, name: 'Review' });
  expect(within(form).getByText('2027-10-12 (UTC)')).toBeInTheDocument();
  expect(within(form).getByText('2027-11-11 (UTC)')).toBeInTheDocument();
  fireEvent.click(within(form).getByRole('button', { name: 'Approve and send key' }));
  await waitFor(() => expect(api.callsTo('requestApprove')).toHaveLength(1));
  expect(api.callsTo('requestApprove')[0]?.body as ApproveBody).toEqual({ licensee: 'Grace Hopper', expiresOn: '2027-10-12' });
});

test('the requests list names the reason and what approving renews', async () => {
  renderApp({ route: '/requests', me: adminMe, handlers: { requestsList: () => ({ items: [openRequest, renewalRequest] }) } });
  const renews = await screen.findByTestId('request-renews');
  expect(renews).toHaveTextContent('Renews lic_example12 (expires 2026-10-30 UTC)');
  expect(within(renews).getByRole('link', { name: 'lic_example12' })).toHaveAttribute('href', '/licenses/lic_example12');
  // Only the renewal says so; the new key request does not.
  expect(screen.getAllByTestId('request-renews')).toHaveLength(1);
  // The new key reached the daily cap; the renewal was asked while approval was required.
  expect(screen.getByText('Daily automatic approvals used up')).toBeInTheDocument();
  expect(screen.getByText('Approval required')).toBeInTheDocument();
});

test('an earlier rejection shows with its day, person and note, in the list and before approving', async () => {
  const title = 'Earlier request rejected on 2026-10-08 (UTC) by Alan Admin (admin@example.org)';
  const note = rejectedBeforeRequest.earlierRejection?.note ?? '';
  renderApp({ route: '/requests', me: adminMe, handlers: { requestsList: () => ({ items: [rejectedBeforeRequest, openRequest] }) } });
  expect(await screen.findByText('An earlier request was rejected')).toBeInTheDocument();
  // Only that request says so; the other one has no earlier rejection.
  expect(screen.getByTestId('request-earlier-rejection')).toHaveTextContent(`${title}: ${note}`);
  fireEvent.click(screen.getByRole('button', { name: 'Approve the request of Lin Chen' }));
  const form = await screen.findByRole('form', { name: 'Approve request' });
  expect(within(form).getByRole('heading', { level: 3, name: 'Customer' })).toBeInTheDocument();
  expect(within(form).getByText(title)).toBeInTheDocument();
  expect(within(form).getByText(note)).toBeInTheDocument();
});

test('an earlier rejection shows whatever the reason, and a rejection of another member is named as one', async () => {
  const blocked: LicenseRequest = { ...rejectedBeforeRequest, id: 'req_blocked', reviewReason: 'blocked' };
  // A request waits after the rejection of any member; this address has none of its own.
  const member: LicenseRequest = { ...renewalRequest, reviewReason: 'rejected_before' };
  renderApp({ route: '/requests', me: adminMe, handlers: { requestsList: () => ({ items: [blocked, member] }) } });
  expect(await screen.findByText('The email address is blocked')).toBeInTheDocument();
  const [first, second] = screen.getAllByTestId('request-earlier-rejection');
  expect(first).toHaveTextContent(/^Earlier request rejected on 2026-10-08 \(UTC\)/);
  expect(second).toHaveTextContent(/^An earlier request of another member of this customer was rejected$/);
  // Decided, there is nothing left to weigh: the server sends no rejection and the page adds none.
  expect(earlierRejectionWords({ ...member, status: 'approved' })).toBeNull();
  expect(earlierRejectionWords(openRequest)).toBeNull();
});

test('approving a renewal proposes one term after the current expiry and keeps the licensee', async () => {
  const { api } = renderApp({
    route: '/requests',
    me: superMe,
    handlers: { requestsList: () => ({ items: [renewalRequest] }), requestApprove: () => ({ request: { ...renewalRequest, status: 'approved' }, license: licenseDetail }) },
  });
  fireEvent.click(await screen.findByRole('button', { name: 'Approve the request of Ada Lovelace' }));
  const form = await screen.findByRole('form', { name: 'Approve request' });
  expect(within(form).getByRole('radio', { name: /Ada Lovelace/ })).toBeChecked();
  fireEvent.click(within(form).getByRole('button', { name: 'Next' }));
  await within(form).findByRole('heading', { level: 3, name: 'Key' });
  // The renewed key keeps the license's licensee: nothing to type.
  expect(within(form).queryByRole('textbox', { name: /Licensee/ })).not.toBeInTheDocument();
  expect(within(form).getByText(/Approving renews lic_example12, whose current key expires 2026-10-30 \(UTC\)/)).toBeInTheDocument();
  fireEvent.click(within(form).getByRole('button', { name: 'Next' }));
  await within(form).findByRole('heading', { level: 3, name: 'Review' });
  // The later of today (2026-10-12) and the current expiry (2026-10-30), plus one term.
  expect(within(form).getByText('2027-10-30 (UTC)')).toBeInTheDocument();
  expect(within(form).getByText('lic_example12, current key expires 2026-10-30 (UTC)')).toBeInTheDocument();
  fireEvent.click(within(form).getByRole('button', { name: 'Approve and send key' }));
  await waitFor(() => expect(api.callsTo('requestApprove')).toHaveLength(1));
  expect(api.callsTo('requestApprove')[0]?.body as ApproveBody).toEqual({ customerId: 'cus_ada', expiresOn: '2027-10-30' });
});

test('a renewal expiry is later than the current one and within the personal term', () => {
  const renews = { licenseId: 'lic_x', expiresOn: '2026-10-30' };
  // In the renew window: one term after the current expiry.
  expect(approvalDefaultExpiry('2026-10-12', renews)).toBe('2027-10-30');
  expect(approvalBounds('2026-10-12', renews)).toEqual({ min: '2026-10-31', max: '2027-11-11' });
  // Expired: one term from today.
  expect(approvalDefaultExpiry('2026-12-01', renews)).toBe('2027-12-01');
  expect(approvalBounds('2026-12-01', renews).min).toBe('2026-12-02');
  // Far ahead (not a renewal request, but the person meanwhile holds one): never past the latest personal expiry.
  expect(approvalDefaultExpiry('2026-10-12', { licenseId: 'lic_x', expiresOn: '2027-06-01' })).toBe('2027-11-11');
  // A new key: one term from today.
  expect(approvalDefaultExpiry('2026-10-12', null)).toBe('2027-10-12');
});
