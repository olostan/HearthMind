import { defineConfig, devices } from '@playwright/test';

export default defineConfig({
  testDir: 'e2e',
  // The mock holds one in-memory state, so tests run one at a time.
  workers: 1,
  reporter: 'list',
  use: { baseURL: 'http://127.0.0.1:8787', trace: 'off' },
  webServer: { command: 'npm run build && node mock/server.mjs', url: 'http://127.0.0.1:8787', reuseExistingServer: false, timeout: 120_000 },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1400, height: 900 } } },
    { name: 'phone', use: { ...devices['Pixel 7'] } },
  ],
});
