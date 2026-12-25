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
  await expect(page.getByText('Signed in to Ring.')).toBeVisible();
  const download = page.getByRole('button', { name: 'Download a batch now' });
  await expect(download).toBeDisabled();
  await page.getByLabel('Front door').check();
  await page.getByLabel('Recognise people and pets on Front door').check();
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(download).toBeEnabled();
});
