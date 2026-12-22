// The bridge's main server and the servers of two people's own accounts at the
// same time (bridge/link.sh, bridge/own.sh): everyone finds the server of
// their account and plays on it, and gets nowhere on the others.
import { test, expect } from '@playwright/test';
import { library, expectPlaying } from './lib.mjs';
import { address, browserOptions, fakeRuns, fakeState, playFilm, signIn } from './signedin.mjs';

const MAIN = process.env.PLEXLAB_TLS_PORT || '32702';
const people = ['labowner', 'labmum', 'labloner'];
let servers; // by owner

test.use(browserOptions);

test.beforeAll(async () => {
  test.skip(!await fakeRuns(), 'the plex.tv stand-in is not running');
  const { devices } = await fakeState();
  servers = Object.fromEntries(devices.map(d => {
    const port = d.owner === 'labowner' ? MAIN : new URL(d.connections[0]).port;
    return [d.owner, { ...d, port, url: address(d, port) }];
  }));
  test.skip(!people.every(p => servers[p]), 'needs bridge/link.sh and bridge/own.sh');
});

const ask = async (server, path, token) => {
  const r = await fetch(`http://127.0.0.1:${server.port}${path}`, { headers: { Accept: 'application/json', ...(token && { 'X-Plex-Token': token }) } });
  return { status: r.status, body: await r.text() };
};

test('three accounts play on their own servers at the same time', async ({ browser }) => {
  const lib = await library();
  const key = lib.items['tmdb://10378'].ratingKey;
  expect(new Set(people.map(p => servers[p].machineIdentifier)).size).toBe(3);
  expect(new Set(people.map(p => servers[p].name)).size, 'their names differ').toBe(3);
  const pages = [];
  try {
    for (const user of people) {
      const context = await browser.newContext(browserOptions);
      const page = await context.newPage();
      pages.push(page);
      await signIn(page, user, people.map(p => servers[p].url));
    }
    await Promise.all(people.map((user, i) => playFilm(pages[i], user, servers[user].machineIdentifier, key)));
    for (const page of pages) await expectPlaying(page, { track: 0 });
    // Each server tells of its own person's playbacks only. (There may be more
    // than one: those of an aborted run stay for a while.)
    const watching = [];
    for (const user of people) {
      const { body } = await ask(servers[user], '/status/sessions', servers[user].token);
      const names = new Set((JSON.parse(body).MediaContainer.Metadata || []).map(m => m.User.title));
      expect(names.size, `people who play on the server of ${user}`).toBe(1);
      watching.push(...names);
    }
    expect(new Set(watching).size, 'each server names another person').toBe(3);
  } finally {
    for (const page of pages) await page.context().close();
  }
});

test('a server of one\'s own is for nobody else', async () => {
  const path = '/library/sections';
  for (const owner of ['labmum', 'labloner']) {
    const mine = servers[owner];
    expect((await ask(mine, path, mine.token)).status).toBe(200);
    // The main server lets everyone on this network in without a token.
    expect((await ask(mine, path)).status, 'without a token').toBe(401);
    for (const other of people.filter(p => p !== owner)) expect((await ask(mine, path, servers[other].token)).status, `${other}'s server token`).toBe(401);
  }
  // plex.tv lists the server to people of the same Plex Home and to those it
  // was shared with; the bridge refuses them all the same.
  for (const user of ['labdad', 'labowner']) {
    const token = servers.labmum.access[user];
    expect(token, `${user} is told of the server`).toBeTruthy();
    expect((await ask(servers.labmum, path, token)).status, user).toBeGreaterThanOrEqual(401);
  }
});

test('what one of them has watched is watched on their server only', async () => {
  const lib = await library();
  const key = lib.items['tmdb://45745'].ratingKey;
  const watched = async p => {
    const { body } = await ask(servers[p], `/library/metadata/${key}`, servers[p].token);
    return JSON.parse(body).MediaContainer.Metadata[0].viewCount || 0;
  };
  const mark = async (how, p) => expect((await ask(servers[p], `/:/${how}?key=${key}&identifier=com.plexapp.plugins.library`, servers[p].token)).status).toBe(200);
  for (const p of people) await mark('unscrobble', p);
  await mark('scrobble', 'labmum');
  expect([await watched('labowner'), await watched('labmum'), await watched('labloner')].map(Boolean)).toEqual([false, true, false]);
  await mark('unscrobble', 'labmum');
});
