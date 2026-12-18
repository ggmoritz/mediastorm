// Live TV in Plex Web goes back to before the tune-in when the channel keeps a
// DVR window of its own and mediastorm's timeshift window is on: Plex Web asks
// whether to watch from the start or live, both play, and the seek bar moves
// between the two. Needs a bridge whose channels come from such a source (the
// real ARD or ZDF); PLEXLAB_ROW picks the guide's row (0: the first channel).
// "From the start" is the later of the recording's and the programme's start,
// as the tune's answer gives them; the programme has to be on for a minute.
import { test, expect } from '@playwright/test';
import { open } from './lib.mjs';

// tune opens the guide, starts the row's programme and answers Plex Web's
// question with choice; it returns the conversions Plex Web starts and where
// the programme can be watched from.
async function tune(page, choice) {
  const starts = [], from = [];
  page.on('response', async r => {
    if (/\/tune/.test(r.url())) {
      // The tuned item and its recording come first in the answer (XML).
      const body = await r.text(), num = re => Number((body.match(re) || [])[1]);
      from.push(Math.max(num(/<TranscodeSession [^>]*timeStamp="([\d.]+)"/) + num(/<TranscodeSession [^>]*minOffsetAvailable="([\d.]+)"/), num(/<Media [^>]*beginsAt="(\d+)"/)));
      return;
    }
    if (!/start\.mpd/.test(r.url())) return;
    const manifest = await r.text().catch(() => '');
    const begins = manifest.match(/availabilityStartTime="([^"]+)"/);
    starts.push({ offset: new URL(r.url()).searchParams.get('offset'), begins: begins && Date.parse(begins[1]) / 1000, at: Date.now() / 1000 });
  });
  await page.getByTestId('sidebarSource').filter({ hasText: /Live TV/ }).first().click();
  const logos = () => page.evaluate(() => [...document.querySelectorAll('[class*="ChannelLogo"] img')].map(i => {
    const r = i.getBoundingClientRect();
    return { x: r.right, y: r.top + r.height / 2 };
  }).sort((a, b) => a.y - b.y));
  await expect.poll(async () => (await logos()).length, { timeout: 30000 }).toBeGreaterThan(2);
  // Right of the channel's logo: the programme on now, or one just over
  // (which offers the channel).
  const row = (await logos())[Number(process.env.PLEXLAB_ROW || 0)];
  await page.mouse.click(row.x + 80, row.y);
  await page.getByRole('button', { name: /Jetzt anschauen|Watch Now|Sender anschauen|Watch Channel/i }).first().click({ timeout: 15000 });
  await page.getByText(choice).first().click({ timeout: 30000 });
  expect(from.length, 'the tune').toBe(1);
  return { starts, from: from[0] };
}

const state = page => page.evaluate(() => {
  const v = document.querySelector('video');
  return v && { at: v.currentTime, width: v.videoWidth, error: v.error?.message || null };
});

async function plays(page) {
  await expect.poll(async () => { const s = await state(page); return s?.width > 0 && s.at > 0.5 || JSON.stringify(s); }, { timeout: 60000, message: 'it plays' }).toBe(true);
  const a = await state(page);
  await page.waitForTimeout(6000);
  const b = await state(page);
  expect(b.at - a.at, 'it goes on').toBeGreaterThan(3);
  expect(b.error).toBeNull();
}

// clickRecorded clicks the seek bar's recorded range at a fraction of it.
async function clickRecorded(page, fraction) {
  await page.mouse.move(640, 400);
  await page.waitForTimeout(1000); // the controls fade in
  const bar = page.locator('[class*="SeekBar-seekBarBuffer"]').first();
  await bar.waitFor({ timeout: 10000 });
  const box = await bar.boundingBox();
  expect(box.width, 'the seek bar shows the recording').toBeGreaterThan(20);
  await page.mouse.click(box.x + box.width * fraction, box.y + box.height / 2);
}

test('live TV: watching from the start, then going live', async ({ page }) => {
  test.setTimeout(240000);
  const errors = await open(page);
  const { starts, from } = await tune(page, /Vom Beginn an schauen|Watch from start/);
  await plays(page);
  // The conversion begins at the start, before the tune.
  expect(starts.length).toBe(1);
  expect(Math.abs(starts[0].begins - from), 'it begins at the start').toBeLessThan(20);
  const back = starts[0].at - from;
  expect(back, 'that is before the tune').toBeGreaterThan(60);
  const before = (await state(page)).at;
  // Near the live end of the bar: the same conversion goes there.
  await clickRecorded(page, 0.99);
  await expect.poll(async () => (await state(page)).at - before, { timeout: 30000, message: 'it jumps towards live' }).toBeGreaterThan(back - 60);
  await plays(page);
  expect(errors).toEqual([]);
});

test('live TV: watching live, then going back before the tune', async ({ page }) => {
  test.setTimeout(240000);
  const errors = await open(page);
  const { starts, from } = await tune(page, /Live anschauen|Watch Live/);
  await plays(page);
  expect(starts[0].at - starts[0].begins, 'it begins at the present').toBeLessThan(60);
  const back = starts[0].at - from;
  // Near the start of the bar: a new conversion from there.
  await clickRecorded(page, 0.02);
  await expect.poll(() => starts.length, { timeout: 30000, message: 'a conversion from the past' }).toBe(2);
  expect(Number(starts[1].offset), 'it asks for an offset in the recording').toBeGreaterThanOrEqual(0);
  expect(starts[1].begins - from, 'it begins near the start').toBeLessThan(back / 5);
  expect(starts[1].begins - from).toBeGreaterThan(-20);
  await plays(page);
  await page.screenshot({ path: 'test-results/livetv-rewind.png' });
  expect(errors).toEqual([]);
});
