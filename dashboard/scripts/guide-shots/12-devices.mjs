// Chapter: managed devices. Every name and address is made up ("Dana's laptop",
// dns.home.example, the documentation ranges), and the enrollment link is one
// fixed sample without a server behind it (SAMPLE_BUNDLE of src/mocks/devices.ts).
import { choose, dialog, fresh, getPage, go, group, main, settle, shot } from './lib.mjs';

/** The mock's laptop uses a new link after 8 seconds. */
const ARRIVAL_MS = 11_000;

export default async function () {
  await group('devices', async () => {
    // Adding the first laptop, from the empty page to the laptop that is there.
    await fresh('admin', { devices: 'new' });
    let page = getPage();
    await go('/devices');
    await shot('devices-empty');
    await main().getByRole('button', { name: 'Add your first device' }).click();
    await settle(700);
    await shot('device-add');
    await dialog().getByRole('textbox', { name: /^Name or address of this server from outside/ }).fill('dns.home.example');
    await settle(300);
    await shot('device-add-outside');
    await dialog().getByRole('button', { name: 'Create link' }).click();
    await dialog().getByText("Dana's laptop").waitFor({ timeout: ARRIVAL_MS });
    await settle(300);
    await shot('device-added');
    await page.context().close();

    // The fleet and one device.
    await fresh('admin', { devices: 'fleet', height: 1100 });
    page = getPage();
    await go('/devices');
    await shot('devices');
    await go('/devices?tab=links');
    await shot('device-links');
    await main().getByRole('button', { name: 'New link' }).click();
    await settle(700);
    await shot('device-link-advanced');
    await page.keyboard.press('Escape');
    await go('/devices/k7q2mfa5xw3c');
    await shot('device-detail');
    await go('/devices/p3xw6rbn2kfa');
    await main().getByRole('button', { name: 'Revoke' }).click();
    await settle(700);
    await shot('device-revoke');
    await page.keyboard.press('Escape');
    await go('/devices/activate');
    await main().getByRole('textbox', { name: 'Code' }).fill('7QKM-2XPA');
    await main().getByRole('button', { name: 'Continue' }).click();
    await settle(500);
    await shot('device-activate');
    await page.context().close();

    // The form is long, so its picture needs a window of its own.
    await fresh('admin', { devices: 'fleet', height: 1700 });
    page = getPage();
    await go('/groups/default/kids');
    const section = page.getByTestId('section-devices');
    await section.getByRole('button', { name: 'Edit Managed devices' }).click();
    await settle(300);
    await choose(section.getByRole('combobox', { name: 'When this server is out of reach' }), /^Answer no names/);
    await shot('device-group-settings', { locator: section });
    await page.context().close();

    // Without a key: the field for it, by the link of the page that asks for one.
    await fresh('admin', { devices: 'nokey', dismissBanner: false });
    await go('/devices');
    await main().getByRole('link', { name: 'Enter a license key' }).click();
    await settle(900);
    await shot('license-key');
  });
}
