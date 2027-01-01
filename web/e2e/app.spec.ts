import { expect, test } from '@playwright/test';
import { go, login, noOverflow } from './helpers';

test.beforeEach(async ({ request }) => { await request.get('/__reset'); });

const errors: string[] = [];
test.beforeEach(({ page }) => {
  errors.length = 0;
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => { if (/Content Security Policy/i.test(m.text())) errors.push(m.text()); });
});
test.afterEach(() => expect(errors).toEqual([]));

test('rejects a wrong password', async ({ page }) => {
  await page.goto('/');
  await page.getByLabel('Name').fill('admin');
  await page.getByLabel('Password').fill('nope');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('alert')).toContainText('Wrong name or password');
});

test('every screen renders without horizontal overflow', async ({ page }) => {
  await login(page);
  await expect(page.getByText('Disk usage above 80%')).toBeVisible();
  await noOverflow(page);
  for (const name of ['Timeline', 'Ask', 'Review', 'Episodes', 'Search', 'People & pets', 'Supplies', 'Receipts', 'Notifications', 'System', 'Privacy', 'Setup', 'System check', 'Clips']) {
    await go(page, name);
    await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
    await noOverflow(page);
  }
});

test('timeline shows gaps and uncertain identity, and opens a clip', async ({ page }, info) => {
  await login(page, '/timeline');
  await expect(page.locator('.coverage-list')).toContainText('camera offline');
  await expect(page.getByText('Alex · likely 72%').first()).toBeVisible();
  await page.locator('.clip-row').first().click();
  if (info.project.name === 'phone') await expect(page).toHaveURL(/\/clips\/a1/);
  await expect(page.locator('video')).toBeVisible();
  await expect(page.getByText('Not an observed fact')).toBeVisible();
});

test('ask: cited statement seeks the player, limitations shown', async ({ page }) => {
  await login(page, '/ask');
  await page.getByLabel('Your question').fill('who was at the door?');
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect(page.getByText('This is likely Alex.')).toBeVisible();
  await expect(page.getByText('unrecorded activity is not visible')).toBeVisible();
  await page.getByRole('button', { name: /▶ Front door/ }).first().click();
  const dialog = page.getByRole('dialog', { name: 'Evidence' });
  await expect.poll(() => dialog.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime)).toBeGreaterThan(2.5);
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(dialog).toBeHidden();
});

test('ask: unsupported is explicit and a correction needs confirmation', async ({ page }) => {
  await login(page, '/ask');
  const ask = async (q: string) => { await page.getByLabel('Your question').fill(q); await page.getByRole('button', { name: 'Ask', exact: true }).click(); };
  await ask('how much milk?');
  await expect(page.getByText('Not supported: supply estimates are not available')).toBeVisible();
  await ask('that was actually Rex');
  await expect(page.getByText('Proposed correction (not saved yet)')).toBeVisible();
  await page.getByRole('button', { name: 'Confirm correction' }).click();
  await expect(page.getByText('Correction saved.')).toBeVisible();
});

test('a suggested name is confirmed in one tap from the picture', async ({ page }) => {
  await login(page, '/review');
  await page.getByRole('button', { name: 'Confirm 1 as Rex' }).click();
  await expect(page.getByText('Nothing needs review.')).toBeVisible();
});

test('a child taken for a dog is corrected in one tap', async ({ page }) => {
  await login(page, '/review');
  await page.getByRole('button', { name: 'It’s a person' }).click();
  await expect(page.getByRole('checkbox', { name: /^Person/ })).toBeVisible();
});

test('a picture that failed to load is asked for again', async ({ page }) => {
  let failed = 0;
  await page.route('**/tracks/*/picture?*', (route) => (failed++ === 0 ? route.abort() : route.continue()));
  await login(page, '/review');
  await page.locator('.crop').first().scrollIntoViewIfNeeded();
  await expect.poll(() => page.locator('img.crop').first().evaluate((e: HTMLImageElement) => e.naturalWidth), { timeout: 10_000 }).toBeGreaterThan(0);
});

test('one visit is one card, and a wrong picture can be left out', async ({ page }) => {
  await page.route('**/api/v1/review', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const one = body.items[0];
    body.items = [one, { ...one, track_id: 't3' }];
    await route.fulfill({ response: res, json: body });
  });
  await login(page, '/review');
  await expect(page.getByRole('button', { name: /^Picture/ })).toHaveCount(2);
  await expect(page.getByRole('button', { name: 'Confirm 2 as Rex' })).toBeEnabled();
  await page.getByRole('button', { name: 'Picture 1' }).click();
  await expect(page.getByRole('button', { name: 'Picture 1' })).toHaveAttribute('aria-pressed', 'false');
  await expect(page.getByRole('button', { name: 'Picture 2' })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: 'Confirm 1 as Rex' })).toBeEnabled();
  // Holding enlarges and leaves the choice as it was.
  await page.getByRole('button', { name: 'Picture 2' }).click({ delay: 700 });
  await expect(page.getByRole('dialog').getByRole('checkbox', { name: 'Include this picture' })).toBeChecked();
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('button', { name: 'Picture 2' })).toHaveAttribute('aria-pressed', 'true');
});

test('a sighting with nobody in it is dismissed in one tap', async ({ page }) => {
  await login(page, '/review');
  await page.getByRole('button', { name: 'Nobody there' }).click();
  await expect(page.getByText('Nothing needs review.')).toBeVisible();
});

test('the video shows who is where, and can be told not to', async ({ page }) => {
  await login(page, '/clips/a1');
  await page.locator('video').evaluate((v: HTMLVideoElement) => { Object.defineProperty(v, 'currentTime', { value: 2, writable: true }); v.dispatchEvent(new Event('timeupdate')); });
  await expect(page.locator('.overlay text')).toHaveText('Alex');
  await page.getByRole('checkbox', { name: 'Show names on the video' }).uncheck();
  await expect(page.locator('.overlay text')).toHaveCount(0);
});

test('review can leave a subject unknown', async ({ page }) => {
  await login(page, '/review');
  await page.getByRole('button', { name: 'Can’t tell — hide' }).click();
  await expect(page.getByText('Nothing needs review.')).toBeVisible();
});

test('privacy: switches, pause and keyboard-accessible mask', async ({ page }) => {
  await login(page, '/privacy');
  const front = page.getByRole('region', { name: 'Front door' });
  await front.getByRole('switch', { name: 'Transcribe audio' }).click();
  await expect(front.getByRole('switch', { name: 'Transcribe audio' })).toBeChecked();
  await front.getByRole('button', { name: 'Edit masks' }).click();
  await front.getByRole('button', { name: 'Add rectangle' }).click();
  await front.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(front.getByText('1 masks')).toBeVisible();
  await page.getByRole('radio', { name: 'Pause analysis (keep archiving)' }).check();
  await page.getByRole('button', { name: 'Apply' }).click();
  await expect(page.locator('.pause-analysis')).toBeVisible();
});

test('adults do not get admin actions; eviction is reported truthfully', async ({ page }) => {
  await login(page, '/clips/a1', 'adult');
  await expect(page.getByRole('button', { name: 'Pin' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Erase' })).toHaveCount(0);
  await page.context().clearCookies();
  await login(page, '/clips/a1');
  await page.getByRole('button', { name: 'Evict video' }).click();
  await page.getByRole('button', { name: 'Confirm' }).click();
  await expect(page.getByText('The video is not available (state: EVICTED).')).toBeVisible();
});

test('supplies from a note, in Ukrainian', async ({ page }) => {
  await login(page, '/supplies');
  const lang = page.getByLabel('Language');
  if (!(await lang.isVisible())) await page.getByRole('button', { name: 'More' }).click();
  await lang.selectOption('uk');
  // On a phone the menu overlays the page until it is closed again.
  const more = page.getByRole('button', { name: 'Ще' });
  if (await more.isVisible()) await more.click();
  await page.getByLabel('Тип').selectOption('ran_out');
  await page.getByLabel('Текст', { exact: true }).fill('Молоко закінчилося');
  await page.getByLabel('Позиції').fill('молоко');
  await page.getByRole('button', { name: 'Зберегти нотатку' }).click();
  await expect(page.getByText('Ймовірно закінчується')).toBeVisible();
  await noOverflow(page);
});

test('offline shows only the shell; no household data is cached', async ({ page, context }) => {
  await login(page, '/timeline');
  await page.evaluate(() => navigator.serviceWorker.ready);
  await page.reload();
  await expect(page.locator('.clip-row').first()).toBeVisible();
  const cached = await page.evaluate(async () => {
    const out: string[] = [];
    for (const k of await caches.keys()) for (const r of await (await caches.open(k)).keys()) out.push(new URL(r.url).pathname);
    return out;
  });
  expect(cached).toContain('/index.html');
  expect(cached.filter((p) => p.startsWith('/api'))).toEqual([]);
  await context.setOffline(true);
  await page.reload();
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(page.locator('.clip-row')).toHaveCount(0);
  await context.setOffline(false);
});

test('the day is told as a story on request', async ({ page }) => {
  await login(page, '/');
  await page.getByRole('button', { name: 'Write the story' }).click();
  await expect(page.getByText('A quiet morning at home.')).toBeVisible();
  await expect(page.getByText('2 of 3 recordings are described.')).toBeVisible();
});

test('clips: a day on one timeline, following one person across cameras', async ({ page }) => {
  await login(page, '/clips');
  await page.getByRole('button', { name: 'Alex' }).click();
  await expect(page.getByText('Following Alex')).toBeVisible();
  await expect(page.locator('.viewer video.on')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Next appearance' })).toBeVisible();
  await expect(page).toHaveURL(/date=\d{4}-\d\d-\d\d&t=\d{10}&camera=/);
  await page.getByText(/^All clips/).click();
  await expect(page.locator('.day-list a').first()).toBeVisible();
  await noOverflow(page);
});
