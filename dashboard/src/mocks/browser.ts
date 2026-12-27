// The MSW service worker for `bun run dev:mock`: the whole /api/v1 surface
// answered in the browser from the fixtures. Production builds never import
// this module (main.tsx guards it with import.meta.env.KUDURRU_MOCK).
import { setupWorker } from 'msw/browser';
import { DEVICE_STATES, mockDevices, seedDeviceQueries, setDeviceState } from './devices';
import { mockKubeDHCP } from './dhcp';
import { handlers, mockDB, signIn } from './handlers';

/**
 * Starts the worker. `?mockUser=admin` (or viewer) signs in without the
 * form, which screenshots and quick checks use; the mock database lives in
 * the page, so a full reload signs out again. `?mockDHCP=kubernetes` shows
 * the DHCP pages as on the Kubernetes store. `?mockDevices=` puts the managed
 * devices into one of DEVICE_STATES (mocks/devices.ts); without it there is a
 * small fleet. A link made in the dialog is used by a laptop after 8 seconds.
 */
export async function startMockWorker(basePath: string): Promise<void> {
  const params = new URLSearchParams(window.location.search);
  const user = params.get('mockUser');
  if (user) signIn(user);
  setDeviceState(mockDB(), DEVICE_STATES.find((s) => s === params.get('mockDevices')) ?? 'fleet');
  seedDeviceQueries(mockDB());
  mockDevices().arrivesAfter = 8000;
  if (params.get('mockDHCP') === 'kubernetes') mockKubeDHCP();
  const worker = setupWorker(...handlers);
  await worker.start({
    serviceWorker: { url: `${basePath}mockServiceWorker.js`, options: { scope: basePath } },
    onUnhandledFrame: 'bypass',
    quiet: true,
  });
}
