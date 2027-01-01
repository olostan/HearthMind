// A small dependency-free accessibility check: names, structure and contrast in
// both colour schemes. It does not replace testing with assistive technology.
import { expect, test, type Page } from '@playwright/test';
import { login, noOverflow } from './helpers';

test.beforeEach(async ({ request }) => { await request.get('/__reset'); });

function audit(): string[] {
  const out: string[] = [];
  const visible = (el: Element) => el.checkVisibility({ checkVisibilityCSS: true }) && el.getClientRects().length > 0;
  const describe = (el: Element) => `${el.tagName.toLowerCase()}.${el.getAttribute('class') ?? ''} "${(el.textContent ?? '').trim().slice(0, 40)}"`;
  const textOf = (ids: string) => ids.split(/\s+/).map((id) => document.getElementById(id)?.textContent ?? '').join(' ').trim();
  for (const el of document.querySelectorAll('button, a[href], input:not([type=hidden]), select, textarea, summary, [tabindex="0"], img, meter, dialog')) {
    if (!visible(el)) continue;
    const labels = [...((el as HTMLInputElement).labels ?? [])].map((l) => l.textContent ?? '').join(' ');
    const named = el.getAttribute('aria-label') || textOf(el.getAttribute('aria-labelledby') ?? '') || labels.trim()
      || (el.tagName === 'IMG' ? (el.hasAttribute('alt') ? el.getAttribute('alt') || 'decorative' : '') : '')
      || (['BUTTON', 'A', 'SUMMARY'].includes(el.tagName) ? (el.textContent ?? '').trim() || el.querySelector('img[alt]:not([alt=""])')?.getAttribute('alt') : '');
    if (!named) out.push(`no accessible name: ${describe(el)}`);
  }
  if (!document.documentElement.lang) out.push('no lang');
  if (!document.querySelector('main')) out.push('no main landmark');
  const h1 = [...document.querySelectorAll('h1')].filter(visible);
  if (h1.length !== 1) out.push(`${h1.length} h1 headings`);
  let level = 1;
  for (const h of document.querySelectorAll('h1,h2,h3,h4')) {
    if (!visible(h)) continue;
    const n = Number(h.tagName[1]);
    if (n > level + 1) out.push(`heading level skipped before ${describe(h)}`);
    level = n;
  }
  const ids = [...document.querySelectorAll('[id]')].map((e) => e.id);
  for (const id of new Set(ids.filter((id, i) => ids.indexOf(id) !== i))) out.push(`duplicate id ${id}`);

  // Contrast of text (WCAG AA) and of form control borders (3:1).
  const rgb = (c: string) => (c.match(/[\d.]+/g) ?? []).map(Number);
  const lum = ([r, g, b]: number[]) => {
    const f = (v: number) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  };
  const ratio = (a: number[], b: number[]) => { const [x, y] = [lum(a), lum(b)].sort((m, n) => n - m); return (x + 0.05) / (y + 0.05); };
  const background = (el: Element | null): number[] => {
    for (; el; el = el.parentElement) {
      const c = rgb(getComputedStyle(el).backgroundColor);
      if (c.length === 3 || c[3] === 1) return c;
    }
    return rgb(getComputedStyle(document.body).backgroundColor);
  };
  for (const el of document.querySelectorAll('body *')) {
    if (!visible(el) || el.closest('.visually-hidden, .skip, svg, video, option, :disabled')) continue;
    const style = getComputedStyle(el);
    if ([...el.childNodes].some((n) => n.nodeType === 3 && n.textContent!.trim())) {
      const size = parseFloat(style.fontSize), large = size >= 24 || (size >= 18.66 && Number(style.fontWeight) >= 700);
      const r = ratio(rgb(style.color), background(el));
      if (r < (large ? 3 : 4.5)) out.push(`contrast ${r.toFixed(2)}: ${describe(el)}`);
    }
    if (el.matches('input:not([type=checkbox]):not([type=radio]), select, textarea')) {
      const r = ratio(rgb(style.borderTopColor), background(el.parentElement));
      if (r < 3) out.push(`control border contrast ${r.toFixed(2)}: ${describe(el)}`);
    }
  }
  return out;
}

const ROUTES = ['/', '/timeline', '/ask', '/review', '/episodes', '/search', '/people', '/people/e1', '/people/e3', '/supplies',
  '/receipts', '/notifications', '/system', '/privacy', '/setup', '/check', '/clips', '/transparency', '/clips/a1'];

async function settle(page: Page) {
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await expect(page.getByText('Loading…')).toHaveCount(0);
}

for (const scheme of ['light', 'dark'] as const) {
  test(`every screen passes the accessibility check (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await login(page);
    const problems: string[] = [];
    for (const route of ROUTES) {
      await page.goto(route);
      await settle(page);
      // Collapsed sections are checked opened.
      for (const s of await page.locator('main summary').all()) if (await s.isVisible()) await s.click();
      await settle(page);
      problems.push(...(await page.evaluate(audit)).map((p) => `${route}: ${p}`));
      await noOverflow(page);
    }
    expect(problems).toEqual([]);
  });
}

test('a destructive dialog works from the keyboard and returns focus', async ({ page }) => {
  await login(page, '/receipts');
  const del = page.getByRole('button', { name: 'Delete receipt' });
  await del.focus();
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Delete receipt' });
  await expect(dialog).toBeVisible();
  expect(await page.evaluate(() => !!document.activeElement?.closest('dialog'))).toBe(true);
  expect(await page.evaluate(audit)).toEqual([]);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(del).toBeFocused();
});
