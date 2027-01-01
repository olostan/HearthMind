import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, query, setApiLanguage, setCsrf, setUnauthorizedHandler } from '../src/api/client';
import { invalidationsFor, parseEvent } from '../src/api/events';
import { Identity } from '../src/components/domain';
import { rectangle } from '../src/components/MaskEditor';
import { dictionaries, I18nProvider, translate, type Key } from '../src/i18n';
import { age, atTime, base64UrlBytes, boxAt, bytes, offset, parseItems, setZone } from '../src/lib/format';

afterEach(() => vi.unstubAllGlobals());

const reply = (status: number, body: unknown) => vi.fn(async () => new Response(JSON.stringify(body), { status }));

describe('api client', () => {
  it('sends CSRF on writes, never on reads or login, and never uses the HTTP cache', async () => {
    const f = reply(200, {});
    vi.stubGlobal('fetch', f);
    setCsrf('tok');
    await api('/cameras');
    await api('/corrections', { method: 'POST', body: {} });
    await api('/auth/login', { method: 'POST', body: {} });
    const headers = (f.mock.calls as unknown as [string, RequestInit][]).map(([, i]) => (i.headers as Record<string, string>)['X-CSRF-Token']);
    expect(headers).toEqual([undefined, 'tok', undefined]);
    expect((f.mock.calls[0] as unknown as [string, RequestInit])[1].cache).toBe('no-store');
  });
  it('maps contract errors and reports an expired session', async () => {
    const gone = vi.fn();
    setUnauthorizedHandler(gone);
    vi.stubGlobal('fetch', reply(401, { error: { code: 'unauthenticated', message: 'sign in' } }));
    await expect(api('/timeline')).rejects.toMatchObject({ status: 401, code: 'unauthenticated' });
    expect(gone).toHaveBeenCalledOnce();
  });
  it('reports network failure distinctly', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('x'); }));
    await expect(api('/system')).rejects.toEqual(new ApiError(0, 'network', 'network'));
  });
  it('drops empty query values', () => expect(query({ a: '', b: undefined, c: 0, d: 'x y' })).toBe('?c=0&d=x+y'));
});

describe('events', () => {
  it('refetches everything on resync or garbage', () => {
    expect(invalidationsFor(parseEvent('{"type":"resync"}'))).toBeNull();
    expect(invalidationsFor(parseEvent('nope'))).toBeNull();
    expect(invalidationsFor({ type: 'asset.created', ref: 'a' })).toContain('timeline');
  });
});

describe('i18n', () => {
  it('has the same placeholders in both languages and no empty string', () => {
    const marks = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort().join();
    for (const k of Object.keys(dictionaries.en) as Key[]) {
      expect(dictionaries.uk[k], k).toBeTruthy();
      expect(marks(dictionaries.uk[k]), k).toBe(marks(dictionaries.en[k]));
    }
  });
  it('substitutes parameters', () => expect(translate('en', 'system.version', { v: '1' })).toBe('Version 1'));
});

describe('identity display', () => {
  const render = (id: Parameters<typeof Identity>[0]['id']) => renderToStaticMarkup(<I18nProvider lang="en"><Identity id={id} /></I18nProvider>);
  it('never names an unknown subject', () => {
    const html = render({ entity_id: 'e1', name: 'Alex', confidence: 0.2, certainty: 'unknown' });
    expect(html).toContain('unknown');
    expect(html).not.toContain('Alex');
  });
  it('qualifies a named hypothesis', () => expect(render({ entity_id: 'e1', name: 'Alex', confidence: 0.4, certainty: 'possible' })).toContain('Alex · possibly 40%'));
});

describe('helpers', () => {
  it('formats', () => {
    expect(offset(65_400)).toBe('1:05');
    expect(bytes(1_500_000)).toBe('1.5 MB');
    expect(age(null)).toBe('—');
  });
  it('parses items without inventing quantities', () => expect(parseItems('milk\n eggs , 6 \n\n')).toEqual([{ name: 'milk' }, { name: 'eggs', quantity_text: '6' }]));
  it('only draws a box near the current time', () => {
    const b = [{ t_ms: 1000 }, { t_ms: 2000 }];
    expect(boxAt(b, 1900)).toEqual({ t_ms: 1900 });
    expect(boxAt(b, 2300)).toBe(b[1]);
    expect(boxAt(b, 5000)).toBeNull();
  });
  it('clamps mask rectangles to the image', () => expect(rectangle(90, -10, 50, 30)).toEqual([[0.9, 0], [1, 0], [1, 0.2], [0.9, 0.2]]));
});

describe('service worker', () => {
  type Handler = (e: unknown) => void;
  function load(extra: Record<string, unknown> = {}, saved: string | null = null) {
    const handlers: Record<string, Handler> = {};
    const self = { location: { origin: 'https://h' }, navigator: { language: 'en-GB' }, addEventListener: (n: string, h: Handler) => { handlers[n] = h; }, ...extra };
    const caches = { match: async () => null, open: async () => ({ match: async () => (saved ? new Response(saved) : undefined) }) };
    const src = readFileSync('public/sw.js', 'utf8').replace('__SHELL__', '["/index.html","/assets/app.js"]');
    new Function('self', 'caches', 'fetch', src)(self, caches, async () => new Response());
    return handlers;
  }
  const handled = (url: string, mode = 'cors', method = 'GET') => {
    const respondWith = vi.fn();
    load().fetch!({ request: { url, mode, method }, respondWith });
    return respondWith.mock.calls.length === 1;
  };
  it('serves only the shell', () => {
    expect(handled('https://h/assets/app.js')).toBe(true);
    expect(handled('https://h/timeline', 'navigate')).toBe(true);
    expect(handled('https://h/api/v1/assets/a/media')).toBe(false);
    expect(handled('https://h/api/v1/assets/a/media', 'navigate')).toBe(false);
    expect(handled('https://h/api/v1/assets/a/thumbnail', 'no-cors')).toBe(false);
    expect(handled('https://h/assets/app.js', 'cors', 'POST')).toBe(false);
  });
  async function push(saved: string | null) {
    const show = vi.fn(async () => {});
    let done: Promise<unknown> = Promise.resolve();
    // Whatever a push might carry must never reach the screen.
    load({ registration: { showNotification: show } }, saved).push!({ data: { text: () => 'Alex is at the door' }, waitUntil: (p: Promise<unknown>) => { done = p; } });
    await done;
    return show.mock.calls[0] as unknown as [string, { body: string; lang: string }];
  }
  it('shows a generic notification in the saved language, ignoring any payload', async () => {
    const [title, options] = await push('uk');
    expect(title).toBe('HearthMind');
    expect(options.lang).toBe('uk');
    expect(options.body).toContain('Відкрийте HearthMind');
    expect((await push(null))[1].body).toBe('There is something new. Open HearthMind to see it.');
  });
  it('opens notifications on click, reusing an open window', async () => {
    const run = async (windows: unknown[]) => {
      const openWindow = vi.fn(async () => null);
      let done: Promise<unknown> = Promise.resolve();
      load({ clients: { matchAll: async () => windows, openWindow } }).notificationclick!({ notification: { close: () => {} }, waitUntil: (p: Promise<unknown>) => { done = p; } });
      await done;
      return openWindow;
    };
    expect(await run([])).toHaveBeenCalledWith('/notifications');
    const open = { postMessage: vi.fn(), focus: vi.fn(async () => {}) };
    expect(await run([open])).not.toHaveBeenCalled();
    expect(open.postMessage).toHaveBeenCalledWith({ type: 'open-notifications' });
    expect(open.focus).toHaveBeenCalled();
  });
});

describe('receipt and push helpers', () => {
  it('decodes a base64url push key', () => expect([...base64UrlBytes('_-8')]).toEqual([255, 239]));
  it('reads a household wall time', () => {
    setZone('Europe/Kyiv');
    expect(atTime('2026-01-10', '12:00')).toBe('2026-01-10T10:00:00.000Z');
    setZone(undefined);
  });
  it('sends a photo as raw bytes with CSRF and the interface language', async () => {
    const f = reply(200, {});
    vi.stubGlobal('fetch', f);
    setCsrf('tok');
    setApiLanguage('uk');
    const photo = new Blob(['x'], { type: 'image/jpeg' });
    await api('/receipts', { method: 'POST', raw: photo });
    setApiLanguage('');
    const init = (f.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect(init.body).toBe(photo);
    expect(init.headers).toMatchObject({ 'Content-Type': 'image/jpeg', 'X-CSRF-Token': 'tok', 'Accept-Language': 'uk' });
  });
  it('refetches receipts on their event instead of everything', () => expect(invalidationsFor({ type: 'receipt.updated', ref: 'r' })).toEqual(['receipts']));
});
