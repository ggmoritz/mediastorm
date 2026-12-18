import { defineConfig } from '@playwright/test';

const BIN = process.platform === 'win32' ? 'bin\\plexlab.exe' : 'bin/plexlab';

// One worker: the tests share the server's watched state and track choice.
export default defineConfig({
  testDir: '.',
  testMatch: '*.spec.mjs',
  workers: 1,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  reporter: [['list']],
  outputDir: '../lab/web-results',
  // Started and stopped with the run; build first: go build -o bin/ ./cmd/plexlab
  webServer: process.env.PLEXLAB_APP ? [] : [
    { command: `${BIN} plextv`, cwd: '..', url: 'http://127.0.0.1:32700/_lab/state', reuseExistingServer: true },
    { command: `${BIN} record -upstream ${process.env.PLEXLAB_WEB || 'http://127.0.0.1:32500'} -listen 127.0.0.1:32443 -tls-from http://127.0.0.1:32700 -out lab/recordings/signed-in`, cwd: '..', url: 'https://127.0.0.1:32443/identity', ignoreHTTPSErrors: true, reuseExistingServer: true },
  ],
  use: {
    // Playwright's own Chromium lacks H.264 and AAC; Edge has them.
    channel: process.env.PLEXLAB_BROWSER || 'msedge',
    viewport: { width: 1280, height: 800 },
    locale: 'de-DE',
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
    launchOptions: { args: ['--autoplay-policy=no-user-gesture-required'] },
  },
});
