// Plex Web signed in to the stand-in for plex.tv.
import { expect } from '@playwright/test';

export const FAKE = process.env.PLEXLAB_PLEXTV || 'http://127.0.0.1:32700';
// The server allows its answers only to this origin. The browser gets the app
// from the lab's server under that name; nothing goes to the real site.
const APP = 'https://app.plex.tv';
const WEB = process.env.PLEXLAB_APP || process.env.PLEXLAB_WEB || 'http://127.0.0.1:32500';

export const fakeState = async () => (await fetch(`${FAKE}/_lab/state`)).json();
export const fakeRuns = () => fetch(`${FAKE}/_lab/state`).then(r => r.ok, () => false);

// Browsers ask people before a site may reach servers on the local network;
// nobody is here to answer.
export const browserOptions = { ignoreHTTPSErrors: true, launchOptions: { args: ['--host-resolver-rules=MAP *.plex.direct 127.0.0.1', '--autoplay-policy=no-user-gesture-required', '--disable-features=LocalNetworkAccessChecks,BlockInsecurePrivateNetworkRequests,PrivateNetworkAccessSendPreflights'] } };

// The server as the account lists it: behind TLS with a plex.direct name.
export const address = (device, port) => `https://127-0-0-1.${device.hash}.plex.direct:${port}`;

// Signs the page in as a user and lets it reach the given servers only.
// Returns what the page asks plex.tv for.
export async function signIn(page, user, servers) {
  const token = (await fakeState()).users.find(u => u.Name === user).Token;
  const asked = [];
  // Interception does not cover websockets: keep them off the real service.
  await page.routeWebSocket(/plex\.tv/, ws => { ws.onMessage(() => {}); });
  await page.route('**/*', async route => {
    const req = route.request(), u = new URL(req.url());
    if (servers.includes(u.origin)) return route.continue();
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
  return asked;
}

// Opens the app, picks a profile of the Plex Home if it asks for one, finds
// the film on the server and starts it from the beginning.
export async function playFilm(page, user, machine, ratingKey) {
  await page.goto(`${APP}/web/index.html`);
  // First start of a browser: choose libraries. The unclaimed reference
  // server is then reported as unprotected; a claimed one is not. Someone who
  // sees several servers is asked for the preferred one before that.
  const prefer = page.getByRole('button', { name: /^(Fortsetzen|Continue)$/i });
  const person = page.getByRole('link', { name: user });
  const setup = page.getByRole('button', { name: /Einrichtung abschließen|Finish Setup/i });
  const account = page.getByTestId('navbarAccountMenuTrigger');
  const started = async () => await setup.isVisible() || await account.isVisible();
  await expect.poll(async () => await person.isVisible() || await prefer.isVisible() || await started(), { timeout: 30000 }).toBe(true);
  if (!await prefer.isVisible() && !await started()) await person.click();
  await expect.poll(async () => await prefer.isVisible() || await started(), { timeout: 30000 }).toBe(true);
  if (await prefer.isVisible()) await prefer.click();
  await expect.poll(started, { timeout: 30000 }).toBe(true);
  if (await setup.isVisible()) await setup.click();
  // Leaving before the setup is done begins it anew.
  await expect(account).toBeVisible({ timeout: 30000 });
  // The app goes to its start page once more after the setup, so ask again
  // until the film is there.
  const film = '#!/server/' + machine + '/details?key=' + encodeURIComponent('/library/metadata/' + ratingKey);
  const notice = page.getByText(/Nicht wieder anzeigen|Don't show (this )?again/i);
  await expect(async () => {
    await page.evaluate(h => { location.hash = h; }, film);
    await expect(notice.or(page.getByTestId('preplay-play')).first()).toBeVisible({ timeout: 4000 });
  }).toPass({ timeout: 40000 });
  if (await notice.isVisible()) await notice.click();
  await page.getByTestId('preplay-play').click();
  await page.getByRole('button', { name: /vo[nm] Anfang|beginning/i }).click({ timeout: 2000 }).catch(() => {});
}
