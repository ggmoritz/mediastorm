// Plex Web, the official app, against the server under test.
import { test, expect } from '@playwright/test';
import { api, library, open, details, postersLoaded, playing, expectPlaying } from './lib.mjs';

const BUNNY = 'tmdb://10378', SINTEL = 'tmdb://45745', STEEL = 'tmdb://133701', DEAD = 'tmdb://10331', NOSFERATU = 'tmdb://653';
let lib, errors;

const key = i => i.ratingKey;
const unwatch = i => api(`/:/unscrobble?identifier=com.plexapp.plugins.library&key=${key(i)}`);

test.beforeAll(async () => { lib = await library(); });
test.beforeEach(async () => { errors = []; });
test.afterEach(async ({ page }) => {
  await page.close(); // ends the playback session
  expect(errors, 'the server answered no request of the app with an error').toEqual([]);
});

async function play(page, item) {
  errors = await open(page, details(lib, item));
  await page.getByTestId('preplay-play').click();
  const resume = page.getByRole('button', { name: /vo[nm] Anfang|from (the )?beginning/i });
  await resume.click({ timeout: 2000 }).catch(() => {});
}

async function seek(page, to) {
  await page.evaluate(t => { document.querySelector('video').currentTime = t; }, to);
}

// Opens the player's settings and picks an entry: list is videoQuality,
// audioStream or subtitlesStream.
async function setting(page, list, entry) {
  await page.mouse.move(600, 300);
  await page.mouse.move(640, 400);
  await page.getByTestId('videoSettingsButton').click({ timeout: 10000 });
  await page.getByTestId(list).click({ timeout: 10000 });
  await page.getByRole('menuitem', { name: entry }).or(page.getByRole('option', { name: entry })).or(page.getByRole('menuitemradio', { name: entry })).first().click({ timeout: 10000 });
}

test('home shows rows with posters', async ({ page }) => {
  errors = await open(page, '#!/');
  await expect(page.getByTestId('hubTitle').first()).toBeVisible();
  await postersLoaded(page);
});

test('the movie library lists every title', async ({ page }) => {
  errors = await open(page, `#!/media/${lib.id}/com.plexapp.plugins.library?source=${lib.sections.movie.key}&pivot=library`);
  const all = (await api(`/library/sections/${lib.sections.movie.key}/all`)).Metadata;
  for (const m of all) await expect(page.getByTestId('metadataTitleLink').filter({ hasText: m.title }).first()).toBeVisible();
  await postersLoaded(page);
});

test('show, season and episode pages', async ({ page }) => {
  errors = await open(page, details(lib, lib.show));
  await expect(page.getByTestId('metadata-title')).toContainText(lib.show.title);
  const seasons = (await api(`/library/metadata/${key(lib.show)}/children?excludeAllLeaves=1`)).Metadata;
  const link = m => page.locator(`a[href*="metadata%2F${key(m)}"]`).first();
  expect(seasons.length).toBe(3); // specials and two seasons
  for (const s of seasons) await expect(link(s)).toBeVisible();
  await link(seasons[1]).click();
  const eps = (await api(`/library/metadata/${key(seasons[1])}/children`)).Metadata;
  for (const e of eps) await expect(page.getByText(e.title).first()).toBeVisible();
  await page.getByText(eps[0].title).first().click();
  await expect(page.getByTestId('preplay-play')).toBeVisible();
});

test('a detail page names versions, audio and subtitles', async ({ page }) => {
  errors = await open(page, details(lib, lib.items[SINTEL]));
  const top = page.getByTestId('metadata-top-level-items').or(page.locator('body')).last();
  await expect(top).toContainText(/Versionen|Versions/);
  await expect(top).toContainText(/Deutsch|English/); // the track the server chose
});

test('search finds a title', async ({ page }) => {
  errors = await open(page, '#!/');
  await page.locator('#quickSearchInput').fill('Sintel');
  await expect(page.getByText('2010').first()).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('metadataTitleLink').filter({ hasText: 'Sintel' }).first()).toBeVisible();
});

test('an MP4 plays and seeks', async ({ page }) => {
  await unwatch(lib.items[BUNNY]);
  await play(page, lib.items[BUNNY]);
  await expectPlaying(page, { track: 0 });
  await seek(page, 300);
  await expectPlaying(page, { around: 300, track: 0 });
  await seek(page, 60);
  await expectPlaying(page, { around: 60, track: 0 });
});

for (const [name, id] of [['HEVC with DTS and TrueHD', STEEL], ['AV1 with AAC 5.1', DEAD], ['an MPEG-2 recording', NOSFERATU]]) {
  test(`${name} plays`, async ({ page }) => {
    await unwatch(lib.items[id]);
    await play(page, lib.items[id]);
    await expectPlaying(page, { track: 0 });
    await seek(page, 100);
    await expectPlaying(page, { around: 100, track: 0 });
  });
}

test('the audio track can be changed while playing', async ({ page }) => {
  const ep = (await api(`/library/metadata/${key(lib.show)}/allLeaves`)).Metadata.find(e => e.parentIndex === 1 && e.index === 1);
  await unwatch(ep);
  const part = (await api(`/library/metadata/${key(ep)}`)).Metadata[0].Media[0].Part[0];
  const audio = part.Stream.filter(s => s.streamType === 2);
  await api(`/library/parts/${part.id}?audioStreamID=${audio[0].id}&allParts=1`, { method: 'PUT' });
  await play(page, ep);
  await expectPlaying(page, { track: 0 });
  await setting(page, 'audioStream', /Englisch|English/i);
  await expectPlaying(page, { track: 1 });
  await api(`/library/parts/${part.id}?audioStreamID=${audio[0].id}&allParts=1`, { method: 'PUT' });
});

test('watching is remembered and resumed', async ({ page }) => {
  const item = lib.items[BUNNY];
  await unwatch(item);
  await play(page, item);
  await expectPlaying(page);
  await seek(page, 200);
  await expectPlaying(page, { around: 200 });
  await page.waitForTimeout(11000); // the app reports every ten seconds
  await page.mouse.move(600, 300);
  await page.getByTestId('closeButton').click();
  await expect.poll(async () => (await api(`/library/metadata/${key(item)}`)).Metadata[0].viewOffset || 0, { timeout: 15000 }).toBeGreaterThan(195000);
  // The page learns of the new position by a notification of the server.
  await expect(page.getByTestId('preplay-play')).toHaveText(/Fortsetzen|Resume/i);
  await page.getByTestId('preplay-play').click();
  await page.getByRole('button', { name: /^(fortsetzen ab|resume from)/i }).click({ timeout: 10000 });
  await expectPlaying(page, { around: 205 });
  await unwatch(item);
});

test('the next episode follows', async ({ page }) => {
  const eps = (await api(`/library/metadata/${key(lib.show)}/allLeaves`)).Metadata.filter(e => e.parentIndex === 1);
  for (const e of eps) await unwatch(e);
  await play(page, eps[0]);
  await expectPlaying(page);
  await page.mouse.move(600, 300);
  await page.mouse.move(640, 400);
  await page.getByTestId('nextButton').click();
  await expect(page.getByTestId('playerControlsContainer')).toContainText(eps[1].title);
  const s = await expectPlaying(page);
  expect(s.second).toBeLessThan(60);
  for (const e of eps) await unwatch(e);
});

test('a text subtitle is shown', async ({ page }) => {
  const ep = (await api(`/library/metadata/${key(lib.items[SINTEL])}`)).Metadata[0];
  for (const m of ep.Media) await api(`/library/parts/${m.Part[0].id}?subtitleStreamID=0&allParts=1`, { method: 'PUT' });
  await unwatch(ep);
  await play(page, ep);
  await expectPlaying(page);
  await setting(page, 'subtitlesStream', /Englisch|English/i);
  // The cues are "SUB <language> <second>", drawn by the app itself or
  // burned in by the server; burned text is not readable here.
  const burned = await page.waitForRequest(r => /subtitles=burn/.test(r.url()), { timeout: 5000 }).catch(() => null);
  if (!burned) await expect(page.getByText(/SUB \w+ \d+/).first()).toBeVisible({ timeout: 20000 });
  await expectPlaying(page);
  for (const m of ep.Media) await api(`/library/parts/${m.Part[0].id}?subtitleStreamID=0&allParts=1`, { method: 'PUT' });
});

test('a picture subtitle is shown', async ({ page }) => {
  const it = (await api(`/library/metadata/${key(lib.items[STEEL])}`)).Metadata[0];
  const part = it.Media[0].Part[0];
  const pgs = part.Stream.find(s => s.streamType === 3 && s.codec === 'pgs');
  await api(`/library/parts/${part.id}?subtitleStreamID=${pgs.id}&allParts=1`, { method: 'PUT' });
  await unwatch(it);
  await play(page, it);
  await expectPlaying(page);
  // The white box is there for two of every four seconds.
  const seen = new Set();
  for (let i = 0; i < 16; i++) { seen.add((await playing(page)).box); await page.waitForTimeout(400); }
  await api(`/library/parts/${part.id}?subtitleStreamID=0&allParts=1`, { method: 'PUT' });
  expect([...seen].sort(), 'the subtitle comes and goes').toEqual([false, true]);
});
