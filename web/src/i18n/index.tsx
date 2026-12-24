import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { en, type Key } from './en';
import { uk } from './uk';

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
    try { localStorage.setItem('hm_lang', lang); } catch { /* ignore */ }
  }, [lang]);
  const value = useMemo<I18n>(() => {
    const full = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'medium' });
    const short = new Intl.DateTimeFormat(lang, { timeStyle: 'medium' });
    return {
      lang, setLang,
      t: (key, params) => translate(lang, key, params),
      dateTime: (iso) => (iso ? full.format(new Date(iso)) : translate(lang, 'common.unknownTime')),
      time: (iso) => short.format(new Date(iso)),
    };
  }, [lang]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useI18n(): I18n {
  const v = useContext(Ctx);
  if (!v) throw new Error('I18nProvider missing');
  return v;
}
