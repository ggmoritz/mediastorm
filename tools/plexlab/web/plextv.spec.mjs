// Plex Web signed in to the stand-in for plex.tv: it must find the server by
// the account alone, as it does at app.plex.tv. Needs "plexlab plextv" and
// "plexlab record -listen 127.0.0.1:32443 -tls-from http://127.0.0.1:32700".
// A server that links itself to the stand-in (the bridge, bridge/link.sh)
// needs no proxy: PLEXLAB_LINKED=1 PLEXLAB_TLS_PORT=<its port>.
import { test, expect } from '@playwright/test';
import { library, expectPlaying } from './lib.mjs';
import { FAKE, address, browserOptions, fakeRuns, fakeState, playFilm, signIn } from './signedin.mjs';

const LINKED = !!process.env.PLEXLAB_LINKED;
const PORT = process.env.PLEXLAB_TLS_PORT || '32443';
const lab = (action, body) => fetch(`${FAKE}/_lab/${action}`, { method: 'POST', body: JSON.stringify(body || {}) });

test.use(browserOptions);

test.beforeAll(async () => {
  test.skip(!await fakeRuns(), 'the plex.tv stand-in is not running');
});

for (const user of ['labowner', 'labchild']) {
  test(`${user} picks their profile, finds the server by the account and plays over TLS`, async ({ page }) => {
    const lib = await library();
    if (!LINKED) {
      await lab('reset');
      await lab('register', { Machine: lib.id, Name: 'plexlab', Version: '1.43.6.11212-lab', URI: `http://127.0.0.1:${PORT}`, HTTPS: true });
    }
    const device = (await fakeState()).devices.find(d => d.machineIdentifier === lib.id);
    expect(device, 'the stand-in lists the server').toBeTruthy();
    const server = address(device, PORT);
    const asked = await signIn(page, 'labowner', [server]);
    const tokens = new Set();
    page.on('request', r => { if (r.url().startsWith(server)) tokens.add(new URL(r.url()).searchParams.get('X-Plex-Token') || r.headers()['x-plex-token'] || ''); });
    try {
      await playFilm(page, user, lib.id, lib.items['tmdb://10378'].ratingKey);
      await expectPlaying(page, { track: 0 });
      // The app must come to the server with the token of the chosen person.
      expect([...tokens]).toContain(device.access[user]);
    } finally {
      const { unknown } = await fakeState();
      if (Object.keys(unknown).length) console.log('not answered by the stand-in', unknown, 'asked', [...new Set(asked)]);
    }
  });
}
