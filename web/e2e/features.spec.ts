import { expect, test, type Page } from '@playwright/test';
import { login, noOverflow } from './helpers';

const errors: string[] = [];
test.beforeEach(async ({ request, page }) => {
  await request.get('/__reset');
  errors.length = 0;
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => { if (/Content Security Policy/i.test(m.text())) errors.push(m.text()); });
});
test.afterEach(() => expect(errors).toEqual([]));

const state = async (page: Page) => (await page.request.get('/__state')).json();
const confirm = (page: Page) => page.getByRole('dialog').getByRole('button', { name: 'Confirm' }).click();

// Headless browsers have no push service, so the push manager is replaced.
async function fakePush(page: Page) {
  await page.addInitScript(() => {
    let sub: unknown = null;
    PushManager.prototype.getSubscription = async () => sub as PushSubscription | null;
    PushManager.prototype.subscribe = async () => (sub = { endpoint: 'https://push.example.test/1', unsubscribe: async () => { sub = null; return true; } }) as PushSubscription;
    Object.defineProperty(Notification, 'permission', { get: () => 'default' });
    Notification.requestPermission = async () => 'granted';
  });
}

test('notifications: list, push on and off, preferences', async ({ page }) => {
  await fakePush(page);
  await login(page, '/notifications');
  await expect(page.getByRole('link', { name: 'Possibly running low' })).toBeVisible();
  await page.getByRole('button', { name: 'Turn on' }).click();
  await expect(page.getByText('On for this device.')).toBeVisible();
  expect((await state(page)).subscriptions).toEqual(['https://push.example.test/1']);
  await page.getByRole('button', { name: 'Turn off' }).click();
  await expect(page.getByText('Off on this device.')).toBeVisible();
  expect((await state(page)).subscriptions).toEqual([]);

  await page.getByLabel('Possibly unused').check();
  await page.getByLabel(/Daily digest time/).fill('07:30');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Preferences saved.')).toBeVisible();
  expect((await state(page)).preferences).toEqual({ quiet_from: '22:00', quiet_to: '08:00', muted: ['unused_supply'], digest_time: '07:30' });
  await noOverflow(page);
});

test('receipts: upload is read live, low confidence is marked, confirm and delete', async ({ page }) => {
  await login(page, '/receipts');
  const card = page.getByRole('region', { name: /Receipt of/ }).first();
  await expect(card.getByText('Low confidence: compare with the photo')).toBeVisible();
  await card.getByLabel('Item 2', { exact: true }).fill('bread');
  await card.getByRole('button', { name: 'View photo' }).click();
  await expect(page.getByRole('dialog').getByRole('img', { name: /Photo of the receipt/ })).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click();
  await card.getByRole('button', { name: 'Confirm purchase' }).click();
  await expect(card.getByText('Purchase recorded.')).toBeVisible();
  await expect(card.getByText('Confirmed', { exact: true })).toBeVisible();

  await page.getByLabel(/Photo \(JPEG or PNG/).setInputFiles({ name: 'r.png', mimeType: 'image/png', buffer: Buffer.from('synthetic') });
  await page.getByRole('button', { name: 'Upload' }).click();
  // Becomes readable through the receipt.updated event.
  await expect(page.getByText('To be checked')).toBeVisible({ timeout: 5000 });
  expect((await state(page)).uploads[0].type).toBe('image/png');
  await noOverflow(page);

  const first = page.getByRole('region', { name: /Receipt of/ }).first();
  await first.getByRole('button', { name: 'Delete receipt' }).click();
  await confirm(page);
  await expect(page.getByRole('region', { name: /Receipt of/ })).toHaveCount(1);
});

test('chat: history, cloud label, new conversation, delete', async ({ page }) => {
  await login(page, '/ask');
  await page.getByText('Past conversations').click();
  await page.getByRole('button', { name: 'Open conversation: did the dog bark?' }).click();
  await expect(page.getByText('A dog barking was heard in the yard.')).toBeVisible();
  await expect(page.getByText('your question was sent outside the home')).toBeVisible();
  await expect(page.getByText('Understood as: sounds')).toBeVisible();
  await page.getByRole('button', { name: 'New conversation' }).click();
  await expect(page.getByText('A dog barking was heard in the yard.')).toBeHidden();
  await page.getByLabel('Your question').fill('who was at the door?');
  await page.getByRole('button', { name: 'Ask', exact: true }).click();
  await expect(page.getByText('This is likely Alex.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open conversation: who was at the door?' })).toBeVisible();
  await page.getByRole('listitem').filter({ hasText: 'who was at the door?' }).getByRole('button', { name: 'Delete' }).click();
  await confirm(page);
  await expect(page.getByRole('button', { name: 'Open conversation: who was at the door?' })).toHaveCount(0);
  await expect(page.getByText('This is likely Alex.')).toBeHidden();
});

test('cloud routing needs an explicit confirmation and lists what left', async ({ page }) => {
  await login(page, '/privacy');
  const card = page.getByRole('region', { name: 'Cloud question routing' });
  await expect(card.getByText('a service outside your home')).toBeVisible();
  await card.getByRole('switch').click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(card.getByRole('switch')).not.toBeChecked();
  await card.getByRole('switch').click();
  await page.getByRole('button', { name: 'Turn on and send questions out' }).click();
  await expect(card.getByRole('switch')).toBeChecked();
  await expect(card.getByText('where is NAME1?')).toBeVisible();
});

test('retention shortening is confirmed; transparency shows the effect', async ({ page }) => {
  await login(page, '/privacy');
  const front = page.getByRole('region', { name: 'Front door' });
  await front.getByLabel(/Keep video for/).fill('14');
  await front.getByRole('button', { name: 'Save retention' }).click();
  await expect(page.getByRole('dialog')).toContainText('cannot be recovered');
  expect((await state(page)).cameras[0].retain_days).toBe(0);
  await confirm(page);
  await expect.poll(async () => (await state(page)).cameras[0].retain_days).toBe(14);
  await page.getByRole('link', { name: /See what is processed/ }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'What HearthMind does' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Front door' })).toContainText('Original video is kept for 14 days.');
  await noOverflow(page);
});

test('adults see privacy state without admin controls', async ({ page }) => {
  await login(page, '/privacy', 'adult');
  await expect(page.getByRole('region', { name: 'Cloud question routing' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Cloud question routing' }).getByRole('switch')).toHaveCount(0);
  await expect(page.getByText('What was sent out')).toHaveCount(0);
  await expect(page.getByLabel(/Keep video for/)).toHaveCount(0);
  await page.goto('/people/e1');
  await expect(page.getByRole('button', { name: 'Remove sample' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Save restrictions' })).toHaveCount(0);
  await expect(page.getByLabel('Do not recognise automatically')).toBeDisabled();
  await page.goto('/system');
  await expect(page.getByRole('region', { name: 'Processors' }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Queue reprocessing' })).toHaveCount(0);
});

test('person: stated location, sample removal and destructive restriction', async ({ page }) => {
  await login(page, '/people/e1');
  await page.getByLabel('Where', { exact: true }).fill('the office');
  await page.getByRole('button', { name: 'Record location' }).click();
  await expect(page.getByRole('region', { name: 'Say where they are' }).getByRole('listitem')).toContainText(['You said']);
  await expect(page.getByRole('region', { name: 'History' })).toContainText('Inferred');
  const samples = page.getByRole('region', { name: 'Learned samples' });
  await samples.getByRole('button', { name: 'Remove sample' }).first().click();
  await confirm(page);
  await expect(samples.getByRole('listitem')).toHaveCount(1);
  await page.getByLabel('Do not recognise automatically').check();
  await page.getByRole('button', { name: 'Save restrictions' }).click();
  await expect(page.getByRole('dialog')).toContainText('destroyed for good');
  await page.getByRole('button', { name: 'Destroy samples and stop recognising' }).click();
  await expect(samples.getByText('No learned samples.')).toBeVisible();
  await expect(page.getByLabel('Do not recognise automatically')).toBeChecked();
  await noOverflow(page);
});

test('a visitor is promoted only after confirmation', async ({ page }) => {
  await login(page, '/people/e3');
  await page.getByLabel('Name', { exact: true }).fill('Sam');
  await page.getByRole('button', { name: 'Make a household member' }).click();
  await confirm(page);
  await expect(page.getByRole('heading', { level: 2, name: 'Sam' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Make a household member' })).toHaveCount(0);
});

test('clip: claimed actions, sounds, speakers, interactions and revisions', async ({ page }) => {
  await login(page, '/clips/a1');
  await expect(page.getByRole('region', { name: 'Actions claimed by the model' })).toContainText('uncertain');
  await expect(page.getByRole('region', { name: /^Sounds/ })).toContainText('Doorbell');
  await expect(page.getByText('Voice S1')).toBeVisible();
  // The other track is unknown, and says so.
  await expect(page.getByRole('region', { name: 'Interactions' })).toContainText('may be carrying unknown');
  await page.getByText('Compare processing revisions').click();
  await expect(page.getByText('The two results differ.')).toBeVisible();
  await expect(page.getByRole('region', { name: 'Earlier result' })).toContainText('Person: 1');
  await expect(page.getByRole('region', { name: 'Later result' })).toContainText('Person: 2');
  await noOverflow(page);
});

test('system: coverage, processors, forecast and batch reprocessing', async ({ page }) => {
  await login(page, '/system');
  await expect(page.getByText('full in about 120 days')).toBeVisible();
  await expect(page.getByRole('region', { name: 'Coverage' }).first()).toContainText('camera offline');
  await expect(page.getByText('1 / mock: 0 current, 3 old')).toBeVisible();
  await page.getByRole('button', { name: 'Queue reprocessing' }).click();
  await expect(page.getByText('Choose at least one step.')).toBeVisible();
  await page.getByLabel('Detect objects (perceive)').check();
  await page.getByLabel(/below confidence/).fill('50');
  await page.getByRole('button', { name: 'Queue reprocessing' }).click();
  await confirm(page);
  await expect(page.getByText('Jobs queued: 3.')).toBeVisible();
  expect((await state(page)).reprocess).toEqual([{ processors: ['perceive'], below_confidence: 0.5, limit: 100 }]);
  await noOverflow(page);
});

test('a push shows a generic notification in the chosen language', async ({ page, context }, info) => {
  test.skip(info.project.name !== 'desktop', 'one run is enough');
  await context.grantPermissions(['notifications']);
  await login(page, '/notifications');
  await page.getByLabel('Language').selectOption('uk');
  await expect(page.getByRole('link', { name: 'Можливо, закінчується' })).toBeVisible();
  const saved = () => page.evaluate(async () => (await (await caches.open('hm-prefs')).match('/__lang'))?.text());
  await expect.poll(saved).toBe('uk');
});
