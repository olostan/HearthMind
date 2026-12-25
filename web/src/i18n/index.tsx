import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { en, type Key } from './en';
import { uk } from './uk';
import { getZone } from '../lib/format';
import { setApiLanguage } from '../api/client';

export type Lang = 'en' | 'uk';
export type { Key };
export const dictionaries: Record<Lang, Record<Key, string>> = { en, uk };

export function translate(lang: Lang, key: Key, params: Record<string, string | number> = {}): string {
  return dictionaries[lang][key].replace(/\{(\w+)\}/g, (m, p) => (p in params ? String(params[p]) : m));
}

function initialLang(): Lang {
  try {
    const saved = localStorage.getItem('hm_lang');
    if (saved === 'en' || saved === 'uk') return saved;
  } catch { /* storage unavailable */ }
  return typeof navigator !== 'undefined' && navigator.language?.startsWith('uk') ? 'uk' : 'en';
}

interface I18n {
  lang: Lang; setLang: (l: Lang) => void;
  t: (key: Key, params?: Record<string, string | number>) => string;
  dateTime: (iso: string | null | undefined) => string;
  time: (iso: string) => string;
}
const Ctx = createContext<I18n | null>(null);

export function I18nProvider({ children, lang: forced }: { children: ReactNode; lang?: Lang }) {
  const [lang, setLang] = useState<Lang>(forced ?? initialLang);
  useEffect(() => {
    document.documentElement.lang = lang;
    // For the service worker, which cannot read localStorage.
    if (typeof caches !== 'undefined') void caches.open('hm-prefs').then((c) => c.put('/__lang', new Response(lang))).catch(() => {});
    try { localStorage.setItem('hm_lang', lang); } catch { /* ignore */ }
  }, [lang]);
  const value = useMemo<I18n>(() => {
    // Before any child query runs, so server-written text matches the interface.
    setApiLanguage(lang);
    // Built on use: the household zone is only known after sign-in.
    const format = (o: Intl.DateTimeFormatOptions) => {
      const cache = new Map<string | undefined, Intl.DateTimeFormat>();
      return (at: Date) => {
        const timeZone = getZone();
        let f = cache.get(timeZone);
        if (!f) cache.set(timeZone, f = new Intl.DateTimeFormat(lang, { ...o, timeZone }));
        return f.format(at);
      };
    };
    const full = format({ dateStyle: 'medium', timeStyle: 'medium' });
    const short = format({ timeStyle: 'medium' });
    return {
      lang, setLang,
      t: (key, params) => translate(lang, key, params),
      dateTime: (iso) => (iso ? full(new Date(iso)) : translate(lang, 'common.unknownTime')),
      time: (iso) => short(new Date(iso)),
    };
  }, [lang]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useI18n(): I18n {
  const v = useContext(Ctx);
  if (!v) throw new Error('I18nProvider missing');
  return v;
}
