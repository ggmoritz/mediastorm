// Helpers for driving Plex Web, the official web app, against a server.
import { expect } from '@playwright/test';

export const BASE = process.env.PLEXLAB_WEB || 'http://127.0.0.1:32500';
// A server without Plex Web of its own is tested with the app from this one.
const APP = process.env.PLEXLAB_APP;
const BITS = 12; // second bar, see internal/media

// Errors the real server answers as well: without plex.tv, and when the app's
// setup looks for an iTunes library (it does so only sometimes).
const NORMAL = [/\/hubs\/popularInLibraries\?/, /\/library\/metadata\/\w+\/userState/, /\/photo\/:\/transcode.*metadata-static\.plex\.tv/, /\/music\/iTunes(\?|$)/];

export async function api(path, init) {
  const r = await fetch(BASE + path, { headers: { Accept: 'application/json', 'X-Plex-Client-Identifier': 'plexlab-check', 'X-Plex-Token': process.env.PLEXLAB_TOKEN || '' }, ...init });
  if (!r.ok) throw new Error(`${r.status} ${path}`);
  const t = await r.text();
  return t.startsWith('{') ? JSON.parse(t).MediaContainer : t;
}

// Finds the lab's titles by external id; the titles themselves are localised.
export async function library() {
  const lib = { id: (await api('/identity')).machineIdentifier, sections: {}, items: {} };
  for (const s of (await api('/library/sections')).Directory) {
    if (s.type !== 'movie' && s.type !== 'show') continue;
    const all = (await api(`/library/sections/${s.key}/all?includeGuids=1`)).Metadata;
    // Other servers have more libraries, and watched titles show up in some of
    // them: the lab's are the last ones with a title of theirs.
    const known = s.type === 'movie' ? 'tmdb://45745' : 'tmdb://33050';
    if (!all?.some(m => m.Guid?.some(g => g.id === known))) continue;
    lib.sections[s.type] = s;
    for (const m of all) {
      for (const g of m.Guid || []) lib.items[g.id] = m;
      if (m.type === 'show' && m.Guid?.some(g => g.id === known)) lib.show = m;
    }
  }
  return lib;
}

// Starts Plex Web without an account and with plex.tv out of reach, so that
// only the server under test can be what makes it work. Returns everything
// the server answered with an error.
export async function open(page, hash = '#!/') {
  const errors = [];
  await page.route(u => u.origin !== BASE, r => r.abort());
  if (APP) {
    await page.route(u => u.origin === BASE && u.pathname.startsWith('/web/'), async r => {
      const u = new URL(r.request().url());
      await r.fulfill({ response: await r.fetch({ url: APP + u.pathname + u.search }) });
    });
  }
  page.on('response', r => {
    // Without plex.tv the app builds these broken addresses itself.
    if (r.status() >= 400 && !r.url().includes('/web/') && !NORMAL.some(n => n.test(r.url()))) errors.push(`${r.status()} ${r.request().method()} ${r.url().replace(/[?&]X-Plex-[^&]*/g, '')}`);
  });
  page.on('pageerror', e => errors.push('page error: ' + e.message));
  await page.goto(`${BASE}/web/index.html`);
  const setup = page.getByRole('button', { name: /Einrichtung abschließen|Finish Setup/i });
  const home = page.getByTestId('hubTitle').first();
  await expect(setup.or(home).first()).toBeVisible({ timeout: 30000 });
  if (await setup.isVisible()) await setup.click();
  await expect(page.getByTestId('sidebarSource').first()).toBeVisible();
  // Once per browser the app warns that the server has no account; the
  // warning covers the first library page.
  const lib = await library();
  await page.goto(`${BASE}/web/index.html#!/media/${lib.id}/com.plexapp.plugins.library?source=${lib.sections.movie.key}`);
  await page.waitForTimeout(2000); // the start page's tiles are gone by then
  const notice = page.getByText(/Nicht wieder anzeigen|Don't show (this )?again/i);
  await expect(notice.or(page.getByTestId('cellItem').first()).first()).toBeVisible({ timeout: 20000 });
  if (await notice.isVisible()) await notice.click();
  await expect(page.getByTestId('cellItem').first()).toBeVisible({ timeout: 20000 });
  await page.goto(`${BASE}/web/index.html${hash}`);
  return errors;
}

export const details = (lib, item) => `#!/server/${lib.id}/details?key=${encodeURIComponent('/library/metadata/' + item.ratingKey)}`;

// Every visible poster must have loaded as a picture.
export async function postersLoaded(page) {
  await expect.poll(() => page.evaluate(() => {
    const urls = [...document.querySelectorAll('[data-testid="cellItem"] *')].map(e => getComputedStyle(e).backgroundImage).filter(b => b.startsWith('url('));
    const imgs = [...document.querySelectorAll('[data-testid="cellItem"] img')];
    return { some: urls.length + imgs.length > 0, broken: imgs.filter(i => i.complete && !i.naturalWidth).length };
  }), { timeout: 15000 }).toEqual({ some: true, broken: 0 });
}

// What the running video shows: time by the player's clock, the second read
// from the picture, and the audio track told by its tone.
export async function playing(page) {
  return page.evaluate(async BITS => {
    const v = document.querySelector('video');
    if (!v) return { none: true };
    const c = document.createElement('canvas');
    c.width = 1200; c.height = 675;
    const g = c.getContext('2d', { willReadFrequently: true });
    const at = v.currentTime;
    g.drawImage(v, 0, 0, c.width, c.height);
    let second = 0, clear = true;
    for (let i = 0; i < BITS; i++) {
      const d = g.getImageData(Math.round((i + 0.5) * c.width / BITS) - 4, Math.round(c.height / 20) - 4, 8, 8).data;
      let l = 0;
      for (let p = 0; p < d.length; p += 4) l += (0.299 * d[p] + 0.587 * d[p + 1] + 0.114 * d[p + 2]) / 64;
      if (l > 170) second |= 1 << (BITS - 1 - i); else if (l > 80) clear = false;
    }
    const box = [0.36, 0.5, 0.64].every(x => { const d = g.getImageData(x * c.width, 0.833 * c.height, 1, 1).data; return d[0] > 190 && d[1] > 190 && d[2] > 190; });
    let track = -1;
    const s = v.captureStream?.();
    if (s?.getAudioTracks().length) {
      const ac = window.__labAudio ||= new AudioContext();
      await ac.resume();
      const a = ac.createAnalyser(); a.fftSize = 8192;
      const src = ac.createMediaStreamSource(new MediaStream(s.getAudioTracks())); src.connect(a);
      await new Promise(r => setTimeout(r, 500));
      const f = new Float32Array(a.frequencyBinCount); a.getFloatFrequencyData(f);
      const p = [440, 880, 1320, 1760].map(h => f[Math.round(h * a.fftSize / ac.sampleRate)]);
      const m = Math.max(...p);
      if (m > -80) track = p.indexOf(m);
      src.disconnect();
    }
    return { at, second: clear ? second : null, track, box, paused: v.paused, ended: v.ended, width: v.videoWidth, height: v.videoHeight, error: v.error?.message || null };
  }, BITS);
}

// Waits until the picture really shows the wanted second and keeps moving.
export async function expectPlaying(page, { around, track } = {}) {
  await expect.poll(async () => {
    const s = await playing(page);
    return s.second !== null && !s.none && Math.abs(s.second - s.at) <= 2 && (around === undefined || s.second >= around - 3 && s.second <= around + 25) && (track === undefined || s.track === track) || JSON.stringify(s);
  }, { timeout: 40000, message: `plays around ${around ?? 'any second'}${track === undefined ? '' : ', audio track ' + track}` }).toBe(true);
  // Polled, because the previous title may have been on screen until now.
  let b;
  await expect.poll(async () => {
    const a = await playing(page);
    await page.waitForTimeout(1500);
    b = await playing(page);
    return b.at - a.at;
  }, { timeout: 20000, message: 'the playback moves on' }).toBeGreaterThan(0.5);
  return b;
}
