// Live TV in Plex Web, which plays it as DASH: the guide shows the channels'
// logos, and the programme on now plays and keeps playing. PLEXLAB_ROW picks
// the guide's row (0: the first channel).
import { test, expect } from '@playwright/test';
import { open } from './lib.mjs';

test('live TV: the guide shows the logos and a channel plays', async ({ page }) => {
  test.setTimeout(180000);
  const errors = await open(page);
  await page.getByTestId('sidebarSource').filter({ hasText: /Live TV/ }).first().click();
  const logos = () => page.evaluate(() => [...document.querySelectorAll('[class*="ChannelLogo"] img')].map(i => {
    const r = i.getBoundingClientRect();
    return { src: i.currentSrc, ok: i.complete && i.naturalWidth > 0, x: r.right, y: r.top + r.height / 2 };
  }));
  await expect.poll(async () => { const l = await logos(); return l.length >= 3 && l.every(i => i.ok) || JSON.stringify(l); }, { timeout: 30000, message: 'every logo in the guide loaded' }).toBe(true);
  // Plex Web loads them without a token, which only works here because the
  // lab lets local addresses in. From elsewhere they have to load as well.
  for (const { src } of await logos()) {
    const r = await fetch(src, { headers: { 'X-Forwarded-For': '203.0.113.9' } });
    expect(r.status, `${new URL(src).pathname} from outside`).toBe(200);
  }
  await page.screenshot({ path: 'test-results/livetv-guide.png' });

  // The programme on now starts right of the channel's logo.
  const rows = (await logos()).sort((a, b) => a.y - b.y);
  const row = rows[Number(process.env.PLEXLAB_ROW || 0)];
  await page.mouse.click(row.x + 80, row.y);
  await page.getByRole('button', { name: /Jetzt anschauen|Watch Now/i }).first().click({ timeout: 15000 });

  const state = () => page.evaluate(() => { const v = document.querySelector('video'); return v ? { at: v.currentTime, width: v.videoWidth, error: v.error?.message || null } : null; });
  await expect.poll(async () => { const s = await state(); return s?.width > 0 && s.at > 1 || JSON.stringify(s); }, { timeout: 60000, message: 'the channel plays' }).toBe(true);
  const a = await state();
  await page.waitForTimeout(8000);
  const b = await state();
  await page.screenshot({ path: 'test-results/livetv-playing.png' });
  expect(b.at - a.at, 'the channel keeps playing').toBeGreaterThan(5);
  expect(b.error).toBeNull();
  expect(errors).toEqual([]);
});
