// Live TV as at app.plex.tv: Plex Web comes from that origin and reaches the
// server over TLS by its plex.direct name. The guide loads channel logos as
// they are named, so a bare path would load from app.plex.tv. Needs
// "plexlab plextv" and "plexlab tuner"; the server must let local addresses
// in, since the stand-in's tokens mean nothing to it.
import { test, expect } from '@playwright/test';
import { library } from './lib.mjs';

const FAKE = 'http://127.0.0.1:32700';
const APP = 'https://app.plex.tv';
const WEB = process.env.PLEXLAB_APP;
const PORT = '32702';
const lab = (action, body) => fetch(`${FAKE}/_lab/${action}`, { method: 'POST', body: JSON.stringify(body || {}) });
test.use({ ignoreHTTPSErrors: true, launchOptions: { args: ['--host-resolver-rules=MAP *.plex.direct 127.0.0.1', '--disable-features=LocalNetworkAccessChecks,BlockInsecurePrivateNetworkRequests,PrivateNetworkAccessSendPreflights'] } });

test('live TV at app.plex.tv: the guide shows the channel logos', async ({ page }) => {
  test.setTimeout(150000);
  test.skip(!await fetch(`${FAKE}/_lab/state`).then(r => r.ok, () => false), 'the plex.tv stand-in is not running');
  const lib = await library();
  await lab('reset');
  await lab('register', { Machine: lib.id, Name: 'plexlab', Version: '1.43.6.11212-lab', URI: `http://127.0.0.1:${PORT}`, HTTPS: true });
  const state = await (await fetch(`${FAKE}/_lab/state`)).json();
  const device = state.devices.find(d => d.machineIdentifier === lib.id);
  const SERVER = `https://127-0-0-1.${device.hash}.plex.direct:${PORT}`;
  await page.routeWebSocket(/plex\.tv/, ws => { ws.onMessage(() => {}); });
  const seen = [];
  await page.route('**/*', async route => {
    const req = route.request(), u = new URL(req.url());
    if (u.origin === SERVER) {
      // The lab bridge lets local addresses in; the stand-in's tokens mean nothing to it.
      const strip = new URL(u); strip.searchParams.delete('X-Plex-Token');
      const headers = { ...req.headers() }; delete headers['x-plex-token'];
      return route.continue({ url: strip.toString(), headers });
    }
    if (u.origin === APP) {
      if (!u.pathname.startsWith('/web/')) return route.fulfill({ status: 404 });
      return route.fulfill({ response: await route.fetch({ url: WEB + u.pathname + u.search }) });
    }
    if (!/(^|\.)plex\.tv$/.test(u.hostname)) { seen.push('ABORT ' + u.origin + u.pathname); return route.abort(); }
    try { await route.fulfill({ response: await route.fetch({ url: FAKE + u.pathname + u.search }) }); } catch { await route.abort(); }
  });
  page.on('response', r => { if (/logo|thumb|photo/.test(r.url())) seen.push(`${r.status()} ${r.url().replace(/X-Plex-Token=[^&]+/g, 'T').slice(0, 220)}`); });
  page.on('requestfailed', r => { if (/logo|thumb|photo/.test(r.url())) seen.push(`FAILED ${r.failure()?.errorText} ${r.url().slice(0, 200)}`); });
  await page.addInitScript(t => localStorage.setItem('myPlexAccessToken', t), state.users.find(u => u.Name === 'labowner').Token);
  await page.goto(`${APP}/web/index.html`);
  await page.getByRole('link', { name: 'labowner' }).click({ timeout: 30000 });
  const setup = page.getByRole('button', { name: /Einrichtung abschließen|Finish Setup/i });
  await page.waitForTimeout(8000);
  if (await setup.isVisible()) await setup.click();
  await page.waitForTimeout(3000);
  await page.goto(`${APP}/web/index.html#!/live-tv`);
  await page.waitForTimeout(6000);
  const src = page.getByTestId('sidebarSource').filter({ hasText: /Live TV/ });
  if (await src.count()) await src.first().click();
  await expect.poll(() => page.locator('[class*="ChannelLogo"] img').count(), { timeout: 30000 }).toBeGreaterThan(2);
  await page.waitForTimeout(3000);
  const logos = await page.evaluate(() => [...document.querySelectorAll('[class*="ChannelLogo"] img')].map(i => ({ src: i.currentSrc.replace(/\.[0-9a-f]{32}\./, ".H."), ok: i.complete && i.naturalWidth > 0 })));
  await page.screenshot({ path: 'test-results/livetv-tls.png' });
  expect(logos.length, 'the guide has logos').toBeGreaterThan(2);
  expect(logos.filter(l => !l.ok), 'logos that did not load').toEqual([]);
  expect([...new Set(seen)].filter(l => /^(4|5)\d\d |^FAILED/.test(l)), 'failed picture requests').toEqual([]);
});
