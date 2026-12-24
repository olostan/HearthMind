import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, query, setCsrf, setUnauthorizedHandler } from '../src/api/client';
import { invalidationsFor, parseEvent } from '../src/api/events';
import { Identity } from '../src/components/domain';
import { rectangle } from '../src/components/MaskEditor';
import { dictionaries, I18nProvider, translate, type Key } from '../src/i18n';
import { age, boxAt, bytes, offset, parseItems } from '../src/lib/format';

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
    expect(boxAt(b, 1900)).toBe(b[1]);
    expect(boxAt(b, 5000)).toBeNull();
  });
  it('clamps mask rectangles to the image', () => expect(rectangle(90, -10, 50, 30)).toEqual([[0.9, 0], [1, 0], [1, 0.2], [0.9, 0.2]]));
});

describe('service worker', () => {
  type Handler = (e: unknown) => void;
  function load() {
    const handlers: Record<string, Handler> = {};
    const self = { location: { origin: 'https://h' }, addEventListener: (n: string, h: Handler) => { handlers[n] = h; } };
    const src = readFileSync('public/sw.js', 'utf8').replace('__SHELL__', '["/index.html","/assets/app.js"]');
    new Function('self', 'caches', 'fetch', src)(self, { match: async () => null }, async () => new Response());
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
});
