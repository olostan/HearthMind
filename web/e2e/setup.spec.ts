import { expect, test } from '@playwright/test';
import { login } from './helpers';

test('an administrator connects Ring from the setup page', async ({ page }) => {
  await login(page);
  await page.goto('/setup');
  await page.getByLabel('Ring email').fill('a@example.com');
  await page.getByLabel('Ring password').fill('not-a-real-password');
  await page.getByRole('button', { name: 'Sign in to Ring' }).click();
  await page.getByLabel('Two-factor code').fill('000000');
  await page.getByRole('button', { name: 'Sign in to Ring' }).click();
  // Signing in completes the first step and opens the next one.
  await expect(page.getByLabel('Front door')).toBeVisible();
  const download = page.getByRole('button', { name: 'Download a batch now' });
  await page.getByLabel('Front door').check();
  await page.getByLabel('Recognise people and pets on Front door').check();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  // Choosing a camera completes that step; downloads are then possible.
  await page.getByText('Downloads', { exact: false }).first().click();
  await expect(download).toBeEnabled();
  await page.getByText('Backup', { exact: false }).first().click();
  await page.getByLabel('Backup folder on the computer').fill('/mnt/backup');
  await page.getByRole('button', { name: 'Turn backup on' }).click();
  await expect(page.getByText('AGE-SECRET-KEY-SYNTHETIC')).toBeVisible();
});

test('the system check offers a fix and clips are browsable', async ({ page }) => {
  await login(page);
  await page.goto('/check');
  await expect(page.getByText('2 processing tasks failed.')).toBeVisible();
  await page.getByRole('button', { name: 'Try again' }).click();
  const turbo = page.getByRole('radio', { name: /Whisper turbo/ });
  await turbo.click(); // checked once the server has confirmed
  await expect(turbo).toBeChecked();
  await page.goto('/clips');
  await page.getByText(/^All clips/).click();
  await expect(page.locator('.day-list a').first()).toBeVisible();
});
