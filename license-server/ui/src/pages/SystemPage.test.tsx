// The portal's settings on the System page: whether personal keys are
// approved automatically, and how many a day. Only settings.write gets the
// Change button; the dialog starts with the current values, checks the
// number before it sends anything, hides it while automatic approval is
// off, sends only what the person changed (nothing changed: no request),
// shows the server's refusal at the control, and on success closes and
// reads the page and the catalog again. The panel says who changed them
// last, once somebody has, and the audit trail names them.
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import type { PortalSettings } from '@shared/api';
import { apiError, type MockHandler } from '../dev/api';
import { adminMe, superMe, systemInfo } from '../dev/fixtures';
import { typeNumber } from '../test/controls';
import { renderApp } from '../test/render';

const NOTICE = 'Requests that already wait stay on the Requests page';

/** The System page over settings that a PATCH changes, as the server does. */
function openSystem(start: Partial<PortalSettings> = {}, settingsUpdate?: MockHandler) {
  let settings: PortalSettings = { ...systemInfo.settings, ...start };
  return renderApp({
    route: '/system',
    me: superMe,
    handlers: {
      system: () => ({ ...systemInfo, settings }),
      settingsUpdate:
        settingsUpdate ?? (({ body }) => (settings = { ...settings, ...(body as Partial<PortalSettings>), updatedAt: '2026-10-12T09:30:00.000Z', updatedBy: { id: 'usr_super', label: 'Sam Super (superadmin@example.org)' } })),
    },
  });
}

const panel = () => screen.findByRole('region', { name: 'Approval' });

async function openDialog() {
  fireEvent.click(within(await panel()).getByRole('button', { name: 'Change' }));
  const dialog = await screen.findByRole('dialog', { name: 'Approval of personal keys' });
  return {
    dialog,
    automatic: within(dialog).getByRole('switch', { name: 'Approve automatically' }),
    perDay: () => within(dialog).queryByRole('spinbutton', { name: /New keys a day/ }),
    save: () => fireEvent.click(within(dialog).getByRole('button', { name: 'Save' })),
  };
}

test('only a superadmin gets the Change button', async () => {
  renderApp({ route: '/system', me: adminMe, handlers: { system: () => systemInfo } });
  const approval = await panel();
  expect(within(approval).getByText('Automatic, up to 50 a day')).toBeInTheDocument();
  expect(within(approval).queryByRole('button', { name: 'Change' })).not.toBeInTheDocument();
});

test('the panel says who changed the settings last, once somebody has', async () => {
  const first = openSystem();
  expect(within(await panel()).queryByText('Last changed')).not.toBeInTheDocument();
  first.unmount();
  openSystem({ updatedAt: '2026-10-11T16:05:00.000Z', updatedBy: { id: null, label: 'Lin Chen (lin@example.org)' } });
  expect(within(await panel()).getByText('Last changed').closest('dt')?.nextElementSibling).toHaveTextContent('2026-10-11 16:05 (UTC) by Lin Chen (lin@example.org)');
});

test('the number: starts as it is, is checked before sending, and closes and refreshes on success', async () => {
  const { api } = openSystem({ personalAutoApproveMaxPerDay: 20 });
  const { dialog, automatic, perDay, save } = await openDialog();
  expect(automatic).toBeChecked();
  expect(perDay()).toHaveValue('20');
  expect(within(dialog).queryByText(NOTICE)).not.toBeInTheDocument();
  for (const [text, message] of [
    ['', 'Required'],
    ['2.5', 'Must be a whole number'],
    ['1000001', 'Between 0 and 1000000'],
  ] as const) {
    typeNumber(perDay()!, text);
    save();
    expect((await within(dialog).findAllByText(message)).length).toBeGreaterThan(0);
  }
  expect(api.callsTo('settingsUpdate')).toHaveLength(0);

  const systemReads = api.callsTo('system').length;
  const catalogReads = api.callsTo('catalog').length;
  typeNumber(perDay()!, '0');
  save();
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(api.callsTo('settingsUpdate').map((c) => c.body)).toEqual([{ personalAutoApproveMaxPerDay: 0 }]);
  expect(await screen.findByText('Saved the approval of personal keys')).toBeInTheDocument();
  expect(await within(await panel()).findByText('Automatic, up to 0 a day')).toBeInTheDocument();
  expect(within(await panel()).getByText(/^2026-10-12 09:30 \(UTC\) by Sam Super/)).toBeInTheDocument();
  expect(api.callsTo('system').length).toBeGreaterThan(systemReads);
  // Catalog.approvalRequired follows the setting: the customer's dialogs read it.
  await waitFor(() => expect(api.callsTo('catalog').length).toBeGreaterThan(catalogReads));
});

test('switched off, the number is neither shown nor sent, even one that is not valid', async () => {
  const { api } = openSystem();
  const { automatic, perDay, save } = await openDialog();
  typeNumber(perDay()!, '');
  fireEvent.click(automatic);
  expect(perDay()).not.toBeInTheDocument();
  save();
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(api.callsTo('settingsUpdate').map((c) => c.body)).toEqual([{ personalAutoApprove: false }]);
  expect(await within(await panel()).findByText('Approval required: a license admin approves each key and renewal')).toBeInTheDocument();
});

test('only what the person changed is sent: a change of somebody else meanwhile stays; nothing changed sends nothing', async () => {
  let settings: PortalSettings = { ...systemInfo.settings };
  const { api, client } = renderApp({
    route: '/system',
    me: superMe,
    handlers: { system: () => ({ ...systemInfo, settings }), settingsUpdate: ({ body }) => (settings = { ...settings, ...(body as Partial<PortalSettings>) }) },
  });
  const { automatic, perDay, save } = await openDialog();
  // Somebody else switches it off, and the page behind the dialog reads it.
  settings = { ...settings, personalAutoApprove: false };
  await client.invalidateQueries();
  expect(await within(await panel()).findByText(/^Approval required/)).toBeInTheDocument();
  expect(automatic).toBeChecked();
  typeNumber(perDay()!, '20');
  save();
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(api.callsTo('settingsUpdate').map((c) => c.body)).toEqual([{ personalAutoApproveMaxPerDay: 20 }]);
  expect(settings).toMatchObject({ personalAutoApprove: false, personalAutoApproveMaxPerDay: 20 });

  (await openDialog()).save();
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(api.callsTo('settingsUpdate')).toHaveLength(1);
});

test('switching it on says that waiting requests stay, and brings the number back', async () => {
  const { api } = openSystem({ personalAutoApprove: false, personalAutoApproveMaxPerDay: 20 });
  const { dialog, automatic, perDay, save } = await openDialog();
  expect(automatic).not.toBeChecked();
  expect(perDay()).not.toBeInTheDocument();
  expect(within(dialog).queryByText(NOTICE)).not.toBeInTheDocument();
  fireEvent.click(automatic);
  expect(perDay()).toHaveValue('20');
  expect(within(dialog).getByText(NOTICE)).toBeInTheDocument();
  save();
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(api.callsTo('settingsUpdate').map((c) => c.body)).toEqual([{ personalAutoApprove: true }]);
});

test("the server's refusal shows at the number until it is edited or hidden, and the dialog stays open", async () => {
  openSystem({}, () => apiError(400, 'invalid', 'Some values are missing or not valid: personalAutoApproveMaxPerDay.', { fields: ['personalAutoApproveMaxPerDay'] }));
  const { dialog, automatic, perDay, save } = await openDialog();
  typeNumber(perDay()!, '20');
  save();
  // An alert, so a screen reader says it.
  expect((await within(dialog).findByText('The approval was not changed')).closest('[role="alert"]')).not.toBeNull();
  expect(within(dialog).getByText('Missing or not valid')).toBeInTheDocument();
  expect(within(dialog).queryByText(/personalAutoApproveMaxPerDay/)).not.toBeInTheDocument();
  expect(perDay()).toHaveAttribute('aria-invalid', 'true');
  typeNumber(perDay()!, '10');
  expect(within(dialog).queryByText('Missing or not valid')).not.toBeInTheDocument();
  save();
  expect(await within(dialog).findByText('The approval was not changed')).toBeInTheDocument();
  fireEvent.click(automatic);
  expect(within(dialog).queryByText('The approval was not changed')).not.toBeInTheDocument();
  expect(screen.getByRole('dialog', { name: 'Approval of personal keys' })).toBeInTheDocument();
});

test('the audit trail names the settings and links to them', async () => {
  const event = { id: '43', at: '2026-10-12T09:30:00.000Z', actor: { id: 'usr_super', label: 'Sam Super' }, action: 'settings.updated', targetType: 'settings', targetId: 'portal', details: { personalAutoApprove: { from: true, to: false } }, ip: null, userAgent: null, requestId: null };
  renderApp({ route: '/audit?action=settings.updated', me: superMe, handlers: { auditList: () => ({ items: [event] }) } });
  const table = await screen.findByRole('table', { name: 'Audit events' });
  expect(within(table).getByText('Portal settings')).toBeInTheDocument();
  expect(within(table).getByRole('link', { name: 'portal' })).toHaveAttribute('href', '/system');
});
