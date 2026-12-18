// Plex Web signed in to the stand-in for plex.tv: it must find the server by
// the account alone, as it does at app.plex.tv. Needs "plexlab plextv" and
// "plexlab record -listen 127.0.0.1:32443 -tls-from http://127.0.0.1:32700".
// A server that links itself to the stand-in (the bridge, bridge/link.sh)
// needs no proxy: PLEXLAB_LINKED=1 PLEXLAB_TLS_PORT=<its port>.
import { test, expect } from '@playwright/test';
import { library, expectPlaying } from './lib.mjs';

const FAKE = process.env.PLEXLAB_PLEXTV || 'http://127.0.0.1:32700';
// The server allows its answers only to this origin. The browser gets the app
// from the lab's server under that name; nothing goes to the real site.
const APP = 'https://app.plex.tv';
const WEB = process.env.PLEXLAB_APP || process.env.PLEXLAB_WEB || 'http://127.0.0.1:32500';
const LINKED = !!process.env.PLEXLAB_LINKED;
// The server as the account lists it: behind TLS with a plex.direct name.
const PORT = process.env.PLEXLAB_TLS_PORT || '32443';
let SERVER;
const lab = (action, body) => fetch(`${FAKE}/_lab/${action}`, { method: 'POST', body: JSON.stringify(body || {}) });

// Browsers ask people before a site may reach servers on the local network;
// nobody is here to answer.
test.use({ ignoreHTTPSErrors: true, launchOptions: { args: ['--host-resolver-rules=MAP *.plex.direct 127.0.0.1', '--autoplay-policy=no-user-gesture-required', '--disable-features=LocalNetworkAccessChecks,BlockInsecurePrivateNetworkRequests,PrivateNetworkAccessSendPreflights'] } });

test.beforeAll(async () => {
  test.skip(!await fetch(`${FAKE}/_lab/state`).then(r => r.ok, () => false), 'the plex.tv stand-in is not running');
});

async function signedIn(page, user) {
  const lib = await library();
  if (!LINKED) {
    await lab('reset');
    await lab('register', { Machine: lib.id, Name: 'plexlab', Version: '1.43.6.11212-lab', URI: `http://127.0.0.1:${PORT}`, HTTPS: true });
  }
  const state = await (await fetch(`${FAKE}/_lab/state`)).json();
  const device = state.devices.find(d => d.machineIdentifier === lib.id);
  expect(device, 'the stand-in lists the server').toBeTruthy();
  SERVER = `https://127-0-0-1.${device.hash}.plex.direct:${PORT}`;
  const token = state.users.find(u => u.Name === user).Token;
  const asked = [];
  // Interception does not cover websockets: keep them off the real service.
  await page.routeWebSocket(/plex\.tv/, ws => { ws.onMessage(() => {}); });
  await page.route('**/*', async route => {
    const req = route.request(), u = new URL(req.url());
    if (u.origin === SERVER) return route.continue();
    if (u.origin === APP) {
      if (!u.pathname.startsWith('/web/')) return route.fulfill({ status: 404 });
      return route.fulfill({ response: await route.fetch({ url: WEB + u.pathname + u.search }) });
    }
    if (!/(^|\.)plex\.tv$/.test(u.hostname)) return route.abort();
    asked.push(`${req.method()} ${u.host}${u.pathname}`);
    try {
      await route.fulfill({ response: await route.fetch({ url: FAKE + u.pathname + u.search }) });
    } catch { await route.abort(); }
  });
  await page.addInitScript(t => localStorage.setItem('myPlexAccessToken', t), token);
  return { lib, asked };
}

for (const user of ['labowner', 'labchild']) {
  test(`${user} picks their profile, finds the server by the account and plays over TLS`, async ({ page }) => {
    const { lib, asked } = await signedIn(page, 'labowner');
    const tokens = new Set();
    page.on('request', r => { if (r.url().startsWith(SERVER)) tokens.add(new URL(r.url()).searchParams.get('X-Plex-Token') || r.headers()['x-plex-token'] || ''); });
    try {
      await page.goto(`${APP}/web/index.html`);
      await page.getByRole('link', { name: user }).click({ timeout: 30000 });
      // First start of a browser: choose libraries. The unclaimed reference
      // server is then reported as unprotected; a claimed one is not.
      const setup = page.getByRole('button', { name: /Einrichtung abschließen|Finish Setup/i });
      const account = page.getByTestId('navbarAccountMenuTrigger');
      await expect.poll(async () => await setup.isVisible() || await account.isVisible(), { timeout: 30000 }).toBe(true);
      if (await setup.isVisible()) await setup.click();
      // The app goes to its start page once more after the setup, so ask again
      // until the film is there.
      const film = '#!/server/' + lib.id + '/details?key=' + encodeURIComponent('/library/metadata/' + lib.items['tmdb://10378'].ratingKey);
      const notice = page.getByText(/Nicht wieder anzeigen|Don't show (this )?again/i);
      await expect(async () => {
        await page.evaluate(h => { location.hash = h; }, film);
        await expect(notice.or(page.getByTestId('preplay-play')).first()).toBeVisible({ timeout: 4000 });
      }).toPass({ timeout: 40000 });
      if (await notice.isVisible()) await notice.click();
      await page.getByTestId('preplay-play').click();
      await page.getByRole('button', { name: /vo[nm] Anfang|beginning/i }).click({ timeout: 2000 }).catch(() => {});
      await expectPlaying(page, { track: 0 });
      // The app must come to the server with the token of the chosen person.
      const state = await (await fetch(`${FAKE}/_lab/state`)).json();
      const want = user === 'labowner' ? state.devices.find(d => d.machineIdentifier === lib.id).token : state.users.find(u => u.Name === user).Access;
      expect([...tokens]).toContain(want);
    } finally {
      const { unknown } = await (await fetch(`${FAKE}/_lab/state`)).json();
      if (Object.keys(unknown).length) console.log('not answered by the stand-in', unknown, 'asked', [...new Set(asked)]);
    }
  });
}
