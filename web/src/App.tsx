import { useEffect, useState } from 'react';
import { unsubscribePush } from './lib/push';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router';
import { useQueryClient } from '@tanstack/react-query';
import { api, ApiError, setCsrf, setUnauthorizedHandler } from './api/client';
import type { Session } from './api/types';
import { useI18n } from './i18n';
import { SessionContext, Shell } from './Shell';
import { Login } from './pages/Login';
import { Today } from './pages/Today';
import { TimelinePage } from './pages/Timeline';
import { ClipPage } from './pages/Clip';
import { Episodes, EpisodePage } from './pages/Episodes';
import { Ask } from './pages/Ask';
import { Search } from './pages/Search';
import { Review } from './pages/Review';
import { People } from './pages/People';
import { EntityPage } from './pages/Entity';
import { Supplies } from './pages/Supplies';
import { SystemPage } from './pages/System';
import { PrivacyPage } from './pages/Privacy';
import { SetupPage } from './pages/Setup';
import { CheckPage } from './pages/Check';
import { ClipsPage } from './pages/Clips';
import { TransparencyPage } from './pages/Transparency';
import { NotificationsPage } from './pages/Notifications';
import { ReceiptsPage } from './pages/Receipts';
import { setZone } from './lib/format';

export function App() {
  const { t } = useI18n();
  const qc = useQueryClient();
  const [session, setSession] = useState<Session | null | undefined>(undefined);
  const [unreachable, setUnreachable] = useState(false);
  const [attempt, setAttempt] = useState(0);

  const start = (s: Session) => { setCsrf(s.csrf); setZone(s.timezone); setSession(s); };
  const end = () => { setCsrf(''); qc.clear(); setSession(null); };

  useEffect(() => {
    setUnauthorizedHandler(end);
    setUnreachable(false);
    api<Session>('/auth/me').then(start).catch((e) => {
      if (e instanceof ApiError && e.status === 401) setSession(null);
      else setUnreachable(true);
    });
  }, [attempt]);

  if (unreachable) return <main className="login">
    <p role="alert" className="notice warn">{navigator.onLine ? t('common.network') : t('app.offline')}</p>
    <button type="button" onClick={() => setAttempt(attempt + 1)}>{t('common.retry')}</button>
  </main>;
  if (session === undefined) return <p role="status">{t('common.loading')}</p>;
  if (session === null) return <Login onSession={start} />;

  // The next person on a shared browser must not inherit this one's notifications.
  const logout = () => {
    unsubscribePush().catch(() => undefined)
      .then(() => api('/auth/logout', { method: 'POST' })).finally(end);
  };
  return <SessionContext.Provider value={{ session, logout }}>
    <BrowserRouter>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Today />} />
          <Route path="timeline" element={<TimelinePage />} />
          <Route path="clips/:id" element={<ClipPage />} />
          <Route path="episodes" element={<Episodes />} />
          <Route path="episodes/:id" element={<EpisodePage />} />
          <Route path="ask" element={<Ask />} />
          <Route path="search" element={<Search />} />
          <Route path="review" element={<Review />} />
          <Route path="people" element={<People />} />
          <Route path="people/:id" element={<EntityPage />} />
          <Route path="supplies" element={<Supplies />} />
          <Route path="system" element={<SystemPage />} />
          <Route path="privacy" element={<PrivacyPage />} />
          <Route path="setup" element={<SetupPage />} />
          <Route path="check" element={<CheckPage />} />
          <Route path="clips" element={<ClipsPage />} />
          <Route path="transparency" element={<TransparencyPage />} />
          <Route path="notifications" element={<NotificationsPage />} />
          <Route path="receipts" element={<ReceiptsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  </SessionContext.Provider>;
}
