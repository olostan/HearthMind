import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Camera, CloudDispatch, CloudStatus, List, Pause, Privacy } from '../api/types';
import { DIMENSIONS } from './Transparency';
import { MaskEditor } from '../components/MaskEditor';
import { ActionStatus, Card, Field, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { getZone } from '../lib/format';

const AFFECTED = ['privacy', 'cameras', 'timeline', 'asset', 'system', 'transparency', 'coverage'];

export function Retention({ camera, admin }: { camera: Camera; admin: boolean }) {
  const { t } = useI18n();
  const current = camera.retain_days ?? 0;
  const [draft, setDays] = useState<string | null>(null);
  const days = draft ?? String(current);
  const [asking, setAsking] = useState(false);
  const patch = useAction((retain_days: number) => api(`/cameras/${camera.id}`, { method: 'PATCH', body: { retain_days } }), AFFECTED);
  const n = Number(days);
  const apply = () => patch.mutate(n, { onSuccess: () => setDays(null) });
  const valid = days !== '' && Number.isInteger(n) && n >= 0 && n <= 3650;
  // Anything that can delete video which is kept today needs a confirmation.
  const destroys = n > 0 && (current === 0 || n < current);
  if (!admin) return <p>{current ? t('retention.days', { n: current }) : t('retention.forever')}</p>;
  return <form className="row end" onSubmit={(e) => { e.preventDefault(); if (destroys) setAsking(true); else apply(); }}>
    <Field label={t('retention.label')}>
      <input type="number" min={0} max={3650} step={1} required value={days} onChange={(e) => setDays(e.target.value)} />
    </Field>
    <button type="submit" disabled={!valid || n === current || patch.isPending}>{t('retention.save')}</button>
    <ActionStatus m={patch} />
    {asking && <Modal title={t('retention.save')} onClose={() => setAsking(false)}>
      <p>{t('retention.confirm', { camera: camera.name, n })}</p>
      <div className="row">
        <button type="button" className="danger" onClick={() => { setAsking(false); apply(); }}>{t('common.confirm')}</button>
        <button type="button" onClick={() => setAsking(false)}>{t('common.cancel')}</button>
      </div>
    </Modal>}
  </form>;
}

function Dispatches() {
  const { t, dateTime } = useI18n();
  const q = useQuery({ queryKey: ['dispatches'], queryFn: () => api<List<CloudDispatch>>('/privacy/cloud/dispatches') });
  return <>
    <h3>{t('cloud.dispatches')}</h3>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('cloud.noDispatches')}</p> : <ul className="plain">
      {l.items.map((d, i) => <li key={i} className="item">
        <span className="muted block">{dateTime(d.at)} · {d.model}</span>
        <span className="dispatch">{d.sent}</span>
      </li>)}
    </ul>}</Loaded>
  </>;
}

function CloudCard({ cloud, admin }: { cloud: CloudStatus; admin: boolean }) {
  const { t } = useI18n();
  const [asking, setAsking] = useState(false);
  const save = useAction((enabled: boolean) => api('/privacy/cloud', { method: 'PUT', body: { enabled } }), ['privacy', 'transparency', 'dispatches']);
  const warning = t('cloud.warning', { provider: cloud.provider, model: cloud.model });
  return <Card title={t('cloud.title')}>
    {!cloud.configured ? <p>{t('cloud.notConfigured')}</p> : <>
      <p>{cloud.enabled ? t('cloud.on', { provider: cloud.provider, model: cloud.model }) : t('cloud.off')}</p>
      <p className="notice warn">{warning}</p>
      {admin && <label className="check">
        <input type="checkbox" role="switch" checked={cloud.enabled} disabled={save.isPending}
          onChange={(e) => (e.target.checked ? setAsking(true) : save.mutate(false))} />
        <span>{t('cloud.switch')}</span>
      </label>}
      <ActionStatus m={save} />
    </>}
    {/* What was sent stays visible even after the provider is removed. */}
    {admin && <Dispatches />}
    {asking && <Modal title={t('cloud.switch')} onClose={() => setAsking(false)}>
      <p>{warning}</p>
      <div className="row">
        <button type="button" className="danger" onClick={() => { setAsking(false); save.mutate(true); }}>{t('cloud.enable')}</button>
        <button type="button" onClick={() => setAsking(false)}>{t('common.cancel')}</button>
      </div>
    </Modal>}
  </Card>;
}

function PasswordCard() {
  const { t } = useI18n();
  const save = useAction((body: Record<string, string>) => api('/auth/password', { method: 'POST', body }));
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget, f = new FormData(form);
    save.mutate({ current: String(f.get('current')), next: String(f.get('next')) }, { onSuccess: () => form.reset() });
  };
  return <Card title={t('password.title')}>
    <form onSubmit={submit}>
      <Field label={t('password.current')}><input name="current" type="password" autoComplete="current-password" required /></Field>
      <Field label={t('password.next')}><input name="next" type="password" autoComplete="new-password" minLength={10} required /></Field>
      <button type="submit" disabled={save.isPending}>{t('password.save')}</button>
      <ActionStatus m={save} ok={t('password.done')} />
    </form>
  </Card>;
}

function CameraCard({ camera, admin }: { camera: Camera; admin: boolean }) {
  const { t } = useI18n();
  const [editing, setEditing] = useState(false);
  const patch = useAction((body: unknown) => api(`/cameras/${camera.id}`, { method: 'PATCH', body }), AFFECTED);
  return <Card title={camera.name}>
    <p className="muted">{camera.location} · {camera.source_provider} · {camera.timezone}</p>
    <fieldset disabled={!admin || patch.isPending}>
      <legend className="visually-hidden">{camera.name}</legend>
      {DIMENSIONS.map((d) => <label key={d} className="check">
        <input type="checkbox" role="switch" checked={camera.policy[d]} onChange={(e) => patch.mutate({ policy: { ...camera.policy, [d]: e.target.checked } })} />
        <span>{t(`policy.${d}`)}</span>
      </label>)}
    </fieldset>
    <Retention camera={camera} admin={admin} />
    <p>{t('privacy.masks.count', { n: camera.masks?.length ?? 0 })}</p>
    {admin && <button type="button" aria-expanded={editing} onClick={() => setEditing(!editing)}>{t('privacy.masks.edit')}</button>}
    {editing && <>
      <p>{t('privacy.masks.intro')}</p>
      <MaskEditor cameraId={camera.id} initial={camera.masks ?? []} saving={patch.isPending} onSave={(masks) => patch.mutate({ masks })} />
    </>}
    <ActionStatus m={patch} />
  </Card>;
}

function AddCamera() {
  const { t } = useI18n();
  const [form, setForm] = useState(0);
  const add = useAction((body: unknown) => api('/cameras', { method: 'POST', body }).then(() => setForm((n) => n + 1)), AFFECTED);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    add.mutate(Object.fromEntries(new FormData(e.currentTarget)));
  }
  return <Card title={t('privacy.addCamera')}>
    <form key={form} onSubmit={submit}>
      <Field label={t('people.name')}><input name="name" required /></Field>
      <Field label={t('privacy.slug')}><input name="slug" required pattern="[a-z0-9\-]{1,40}" /></Field>
      <Field label={t('privacy.location')}><input name="location" /></Field>
      <Field label={t('privacy.timezone')}><input name="timezone" required defaultValue={getZone() ?? Intl.DateTimeFormat().resolvedOptions().timeZone} /></Field>
      <Field label={t('privacy.provider')}><select name="source_provider"><option value="ring">Ring</option><option value="manual">manual</option></select></Field>
      <Field label={t('privacy.sourceRef')}><input name="source_ref" /></Field>
      <button type="submit" className="primary">{t('privacy.addCamera')}</button>
    </form>
    <ActionStatus m={add} />
  </Card>;
}

function PauseCard({ current, admin }: { current: Pause; admin: boolean }) {
  const { t } = useI18n();
  const [pause, setPause] = useState(current);
  const save = useAction(() => api('/privacy/pause', { method: 'PUT', body: { pause } }), AFFECTED);
  return <Card title={t('privacy.pause')}>
    <p className="notice">{t('privacy.pause.warning')}</p>
    <p><strong className={`chip pause-${current}`}>{t(`privacy.pause.${current}`)}</strong></p>
    {admin && <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <fieldset>
        <legend>{t('privacy.pause')}</legend>
        {(['none', 'ingest', 'analysis'] as const).map((p) => <label key={p} className="check">
          <input type="radio" name="pause" checked={pause === p} onChange={() => setPause(p)} />
          <span>{t(`privacy.pause.${p}`)}</span>
        </label>)}
      </fieldset>
      <button type="submit" className="primary">{t('privacy.pause.apply')}</button>
    </form>}
    <ActionStatus m={save} />
  </Card>;
}

export function PrivacyPage() {
  const { t } = useI18n();
  const { admin } = useSession();
  const q = useQuery({ queryKey: ['privacy'], queryFn: () => api<Privacy>('/privacy') });
  return <Page title={t('nav.privacy')}>
    <p><Link to="/transparency">{t('transparency.link')}</Link></p>
    {!admin && <p className="notice">{t('privacy.adminOnly')}</p>}
    <Loaded q={q}>{(p) => <>
      <PauseCard key={p.pause} current={p.pause} admin={admin} />
      <CloudCard cloud={p.cloud} admin={admin} />
      {p.visitor_retention_hours != null && <p>{t('privacy.visitor', { hours: p.visitor_retention_hours })}</p>}
      <h2>{t('privacy.cameras')}</h2>
      {p.cameras.length === 0 ? <p>{t('privacy.noCameras')}</p> : <div className="grid">
        {p.cameras.map((c) => <CameraCard key={c.id} camera={c} admin={admin} />)}
      </div>}
      {admin && <AddCamera />}
    </>}</Loaded>
    <PasswordCard />
  </Page>;
}
