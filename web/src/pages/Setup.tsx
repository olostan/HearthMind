import { useState, type FormEvent, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Camera, List, Overview, RingCamera, RingStatus } from '../api/types';
import { ActionStatus, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { Retention } from './Privacy';

const AFFECTED = ['ring', 'ring-cameras', 'cameras', 'privacy', 'system', 'coverage', 'overview', 'diagnostics'];

function SignIn() {
  const { t } = useI18n();
  const [needCode, setNeedCode] = useState(false);
  const [result, setResult] = useState('');
  const login = useAction(async (body: Record<string, string>) => {
    const out = await api<{ result: string }>('/ring/login', { method: 'POST', body });
    setResult(out.result);
    if (out.result === 'need_code') setNeedCode(true);
  }, AFFECTED);
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    login.mutate({ email: String(f.get('email')), password: String(f.get('password')), code: String(f.get('code') ?? '') });
  };
  return <form onSubmit={submit}>
    <p>{t('setup.signin.intro')}</p>
    <Field label={t('setup.email')}><input name="email" type="email" autoComplete="off" required /></Field>
    <Field label={t('setup.password')}><input name="password" type="password" autoComplete="off" required /></Field>
    {needCode && <Field label={t('setup.code')}><input name="code" inputMode="numeric" autoComplete="one-time-code" required /></Field>}
    {result === 'need_code' && <p role="status" className="notice">{t('setup.codeSent')}</p>}
    {result === 'failed' && <p role="alert" className="notice warn">{t('setup.failed')}</p>}
    {login.isError && <ActionStatus m={login} />}
    <button type="submit" className="primary" disabled={login.isPending}>{t('setup.signin.submit')}</button>
  </form>;
}

function Cameras() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['ring-cameras'], queryFn: () => api<List<RingCamera>>('/ring/cameras'), retry: false });
  const [draft, setDraft] = useState<RingCamera[] | null>(null);
  const save = useAction((cameras: RingCamera[]) => api('/ring/cameras', { method: 'PUT', body: { cameras } }), AFFECTED);
  return <Loaded q={q}>{(l) => {
    const items = draft ?? l.items;
    const change = (ref: string, patch: Partial<RingCamera>) => setDraft(items.map((c) => (c.ref === ref ? { ...c, ...patch } : c)));
    return <form onSubmit={(e) => { e.preventDefault(); save.mutate(items, { onSuccess: () => setDraft(null) }); }}>
      <ul className="plain">{items.map((c) => <li key={c.ref} className="item">
        <label className="check">
          <input type="checkbox" checked={c.selected} onChange={(e) => change(c.ref, { selected: e.target.checked })} />
          <strong>{c.name}</strong>
        </label>
        {!c.has_subscription && <p className="notice warn">{t('setup.noSubscription')}</p>}
        {c.selected && <label className="check">
          <input type="checkbox" checked={c.identity} onChange={(e) => change(c.ref, { identity: e.target.checked })} />
          <span>{t('setup.identity', { camera: c.name })}</span>
        </label>}
      </li>)}</ul>
      <button type="submit" className="primary" disabled={save.isPending}>{t('common.save')}</button>
      <ActionStatus m={save} />
    </form>;
  }}</Loaded>;
}

function Downloads({ ring }: { ring: RingStatus }) {
  const { t, dateTime } = useI18n();
  const start = useAction(() => api('/ring/download', { method: 'POST' }), AFFECTED);
  const auto = useAction((on: boolean) => api('/ring/auto', { method: 'PUT', body: { auto: on } }), AFFECTED);
  const days = useAction((n: number) => api('/ring/days', { method: 'PUT', body: { days: n } }), AFFECTED);
  const count = (...states: string[]) => states.reduce((n, s) => n + (ring.events[s] ?? 0), 0);
  return <>
    <p role="status">{t('setup.counts', {
      done: count('ACKNOWLEDGED', 'READY'), waiting: ring.waiting, failed: count('FAILED', 'UNAVAILABLE'),
    })}</p>
    {ring.older > 0 && <p className="muted">{t('setup.older', { n: ring.older })}</p>}
    <Field label={t('setup.days')}>
      <select value={ring.days} disabled={days.isPending} onChange={(e) => days.mutate(Number(e.target.value))}>
        {[...new Set([1, 3, 7, 30, 0, ring.days])].map((n) => <option key={n} value={n}>{n === 0 ? t('setup.days.all') : t('setup.days.n', { n })}</option>)}
      </select>
    </Field>
    <p className="muted">{t('setup.days.note', { batch: ring.batch })}</p>
    <ActionStatus m={days} />
    {ring.last_cycle_at && <p className="muted">{t('setup.lastRun', { at: dateTime(ring.last_cycle_at), status: ring.status })}</p>}
    {ring.blocked && <p className="notice warn">{t('setup.blocked')}</p>}
    {ring.allowed.length === 0 && <p>{t('setup.chooseFirst')}</p>}
    <button type="button" className="primary" disabled={ring.syncing || ring.allowed.length === 0 || start.isPending} onClick={() => start.mutate()}>
      {ring.syncing ? t('setup.downloading') : t('setup.download')}
    </button>
    <ActionStatus m={start} />
    <label className="check">
      <input type="checkbox" role="switch" checked={ring.auto} disabled={auto.isPending} onChange={(e) => auto.mutate(e.target.checked)} />
      <span>{t('setup.auto')}</span>
    </label>
    <p className="muted">{t('setup.auto.note')}</p>
    <ActionStatus m={auto} />
    <p><Link to="/timeline">{t('nav.timeline')}</Link> · <Link to="/people">{t('nav.people')}</Link></p>
  </>;
}

function Backup({ done }: { done: boolean }) {
  const { t } = useI18n();
  const [key, setKey] = useState('');
  const save = useAction(async (dir: string) => setKey((await api<{ key: string }>('/setup/backup', { method: 'POST', body: { dir } })).key), AFFECTED);
  if (key) return <>
    <p className="notice warn">{t('setup.backup.key')}</p>
    <p className="dispatch"><code>{key}</code></p>
    <div className="row">
      <a className="button" download="hearthmind-backup-key.txt" href={`data:text/plain,${encodeURIComponent(key + '\n')}`}>{t('setup.backup.save')}</a>
      <button type="button" onClick={() => setKey('')}>{t('setup.backup.saved')}</button>
    </div>
  </>;
  return <form onSubmit={(e) => { e.preventDefault(); save.mutate(String(new FormData(e.currentTarget).get('dir'))); }}>
    <p>{t(done ? 'setup.backup.on' : 'setup.backup.intro')}</p>
    <Field label={t('setup.backup.folder')}><input name="dir" required placeholder="/mnt/backup/hearthmind" autoComplete="off" /></Field>
    <button type="submit" disabled={save.isPending}>{t(done ? 'setup.backup.replace' : 'setup.backup.on.button')}</button>
    <ActionStatus m={save} />
  </form>;
}

/** One numbered step; the first unfinished one is open. */
function Step({ n, title, done, open, children }: { n: number; title: string; done: boolean; open: boolean; children: ReactNode }) {
  const { t } = useI18n();
  return <details className="card step" open={open}>
    <summary><h2 className="step-title">{n}. {title}</h2> <span className="chip">{t(done ? 'setup.done' : 'setup.todo')}</span></summary>
    {children}
  </details>;
}

export function SetupPage() {
  const { t } = useI18n();
  const { admin } = useSession();
  const ringQ = useQuery({
    queryKey: ['ring'], enabled: admin, queryFn: () => api<RingStatus>('/ring'),
    refetchInterval: (query) => (query.state.data?.syncing ? 3_000 : 30_000),
  });
  const overview = useQuery({ queryKey: ['overview'], enabled: admin, queryFn: () => api<Overview>('/overview'), refetchInterval: 15_000 });
  const cameras = useQuery({ queryKey: ['cameras'], enabled: admin, queryFn: () => api<List<Camera>>('/cameras') });
  if (!admin) return <Page title={t('nav.setup')}><p>{t('privacy.adminOnly')}</p></Page>;
  return <Page title={t('nav.setup')}>
    <Loaded q={ringQ}>{(ring) => <Loaded q={overview}>{(o) => {
      const recorded = cameras.data?.items.filter((c) => c.policy.capture) ?? [];
      const steps: { title: string; done: boolean; body: ReactNode }[] = [
        { title: t('setup.signin'), done: ring.authenticated,
          body: !ring.configured ? <p className="notice warn">{t('setup.notRunning')}</p> : ring.authenticated ? <p>{t('setup.signedIn')}</p> : <SignIn /> },
        { title: t('setup.cameras'), done: ring.allowed.length > 0,
          body: ring.authenticated ? <Cameras /> : <p>{t('setup.signinFirst')}</p> },
        { title: t('setup.retention'), done: recorded.length > 0 && recorded.every((c) => !!c.retain_days),
          body: <>
            <p>{t('setup.retention.intro')}</p>
            {recorded.map((c) => <div key={c.id}><h3>{c.name}</h3><Retention camera={c} admin /></div>)}
          </> },
        { title: t('setup.backup'), done: o.backup, body: <Backup done={o.backup} /> },
        { title: t('setup.downloads'), done: o.clips > 0,
          body: ring.authenticated ? <Downloads ring={ring} /> : <p>{t('setup.signinFirst')}</p> },
        { title: t('setup.family'), done: o.people > 0,
          body: <><p>{t('setup.family.intro')}</p><p><Link to="/people">{t('nav.people')}</Link></p></> },
        { title: t('setup.name'), done: o.recognised > 0,
          body: <><p>{t('setup.name.intro')}</p><p><Link to="/clips">{t('nav.clips')}</Link> · <Link to="/review">{t('nav.review')}</Link></p></> },
      ];
      // Retention and backup can be left for later without hiding the steps after them.
      const next = steps.findIndex((s) => !s.done);
      return <>
        <p role="status">{t('setup.progress', { done: steps.filter((s) => s.done).length, total: steps.length })} <Link to="/check">{t('nav.check')}</Link></p>
        <progress value={steps.filter((s) => s.done).length} max={steps.length} aria-label={t('nav.setup')} />
        {steps.map((s, i) => <Step key={i} n={i + 1} title={s.title} done={s.done} open={i === next}>{s.body}</Step>)}
      </>;
    }}</Loaded>}</Loaded>
  </Page>;
}
