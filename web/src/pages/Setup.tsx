import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { List, RingCamera, RingStatus } from '../api/types';
import { ActionStatus, Card, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';

const AFFECTED = ['ring', 'ring-cameras', 'cameras', 'privacy', 'system', 'coverage'];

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
  const count = (...states: string[]) => states.reduce((n, s) => n + (ring.events[s] ?? 0), 0);
  return <>
    <p role="status">{t('setup.counts', {
      done: count('ACKNOWLEDGED', 'READY'), waiting: count('DISCOVERED', 'DOWNLOADING'), failed: count('FAILED', 'UNAVAILABLE'),
    })}</p>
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

export function SetupPage() {
  const { t } = useI18n();
  const { admin } = useSession();
  const q = useQuery({
    queryKey: ['ring'], enabled: admin, queryFn: () => api<RingStatus>('/ring'),
    refetchInterval: (query) => (query.state.data?.syncing ? 3_000 : 30_000),
  });
  if (!admin) return <Page title={t('nav.setup')}><p>{t('privacy.adminOnly')}</p></Page>;
  return <Page title={t('nav.setup')}>
    <Loaded q={q}>{(ring) => !ring.configured ? <p className="notice warn">{t('setup.notRunning')}</p> : <div className="columns">
      <div>
        <Card title={t('setup.signin')}>
          {ring.authenticated ? <p>{t('setup.signedIn')}</p> : <SignIn />}
        </Card>
        {ring.authenticated && <Card title={t('setup.cameras')}><Cameras /></Card>}
      </div>
      <div>{ring.authenticated && <Card title={t('setup.downloads')}><Downloads ring={ring} /></Card>}</div>
    </div>}</Loaded>
  </Page>;
}
