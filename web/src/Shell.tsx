import { createContext, useContext, useEffect, useRef, useState } from 'react';
import { NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { useQueryClient } from '@tanstack/react-query';
import { invalidationsFor, parseEvent } from './api/events';
import type { Session } from './api/types';
import { useI18n, type Key, type Lang } from './i18n';

export const SessionContext = createContext<{ session: Session; logout: () => void } | null>(null);
export function useSession() {
  const s = useContext(SessionContext);
  if (!s) throw new Error('no session');
  return { ...s, admin: s.session.user.role === 'admin' };
}

export const NAV: { to: string; key: Key; primary?: boolean }[] = [
  { to: '/', key: 'nav.today', primary: true },
  { to: '/clips', key: 'nav.clips', primary: true },
  { to: '/timeline', key: 'nav.timeline' },
  { to: '/ask', key: 'nav.ask', primary: true },
  { to: '/review', key: 'nav.review', primary: true },
  { to: '/episodes', key: 'nav.episodes' },
  { to: '/search', key: 'nav.search' },
  { to: '/people', key: 'nav.people' },
  { to: '/supplies', key: 'nav.supplies' },
  { to: '/receipts', key: 'nav.receipts' },
  { to: '/notifications', key: 'nav.notifications' },
  { to: '/system', key: 'nav.system' },
  { to: '/privacy', key: 'nav.privacy' },
  { to: '/setup', key: 'nav.setup' },
  { to: '/check', key: 'nav.check' },
];

export function LanguageSelect() {
  const { lang, setLang, t } = useI18n();
  const qc = useQueryClient();
  const shown = useRef(lang);
  // Server-written text must be fetched again in the new language.
  useEffect(() => {
    if (shown.current !== lang) { shown.current = lang; void qc.invalidateQueries(); }
  }, [lang, qc]);
  return <label className="field lang"><span>{t('app.language')}</span>
    <select value={lang} onChange={(e) => setLang(e.target.value as Lang)}>
      <option value="en">English</option>
      <option value="uk">Українська</option>
    </select>
  </label>;
}

/** SSE with resync: EventSource resends Last-Event-ID itself; a lost or reset stream refetches. */
function useLiveUpdates() {
  const qc = useQueryClient();
  const [lost, setLost] = useState(false);
  useEffect(() => {
    let source: EventSource;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let dropped = false;
    const resync = () => void qc.invalidateQueries();
    const connect = () => {
      source = new EventSource('/api/v1/events');
      source.onopen = () => { setLost(false); if (dropped) { dropped = false; resync(); } };
      source.onmessage = (e) => {
        const keys = invalidationsFor(parseEvent(e.data));
        if (!keys) resync();
        else for (const k of keys) void qc.invalidateQueries({ queryKey: [k] });
      };
      source.addEventListener('resync', resync);
      source.onerror = () => {
        dropped = true; setLost(true);
        if (source.readyState === EventSource.CLOSED) {
          clearTimeout(timer);
          timer = setTimeout(connect, 5000);
        }
      };
    };
    connect();
    return () => { clearTimeout(timer); source.close(); };
  }, [qc]);
  return lost;
}

function useOnline() {
  const [online, setOnline] = useState(navigator.onLine);
  useEffect(() => {
    const on = () => setOnline(true), off = () => setOnline(false);
    addEventListener('online', on); addEventListener('offline', off);
    return () => { removeEventListener('online', on); removeEventListener('offline', off); };
  }, []);
  return online;
}

export function Shell() {
  const { t } = useI18n();
  const { session, logout } = useSession();
  const lost = useLiveUpdates();
  const online = useOnline();
  const location = useLocation();
  const [more, setMore] = useState(false);
  const main = useRef<HTMLElement>(null);
  const first = useRef(true);
  const navigate = useNavigate();
  const moreButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!('serviceWorker' in navigator)) return;
    const on = (e: MessageEvent) => { if (e.data?.type === 'open-notifications') navigate('/notifications'); };
    navigator.serviceWorker.addEventListener('message', on);
    return () => navigator.serviceWorker.removeEventListener('message', on);
  }, [navigate]);
  useEffect(() => {
    setMore(false);
    if (first.current) { first.current = false; return; }
    main.current?.focus();
  }, [location.pathname]);
  return <div className="shell">
    <a href="#main" className="skip">{t('app.skip')}</a>
    <nav aria-label={t('nav.main')} onKeyDown={(e) => {
      if (e.key === 'Escape' && more) { setMore(false); moreButton.current?.focus(); }
    }}>
      <span className="brand">HearthMind</span>
      <ul>
        {NAV.map((n) => <li key={n.to} className={n.primary ? 'primary-item' : `secondary-item ${more ? 'open' : ''}`}>
          <NavLink to={n.to} end={n.to === '/'}>{t(n.key)}</NavLink>
        </li>)}
        <li className="more-item">
          <button type="button" ref={moreButton} aria-expanded={more} onClick={() => setMore(!more)}>{t('nav.more')}</button>
        </li>
      </ul>
      <div className={`account ${more ? 'open' : ''}`}>
        <span>{session.user.name}</span>
        <LanguageSelect />
        <button type="button" onClick={logout}>{t('app.signout')}</button>
      </div>
    </nav>
    <main id="main" ref={main} tabIndex={-1}>
      {!online && <p role="status" className="notice warn">{t('app.offline')}</p>}
      {online && lost && <p role="status" className="notice">{t('app.live.lost')}</p>}
      <Outlet />
    </main>
  </div>;
}
