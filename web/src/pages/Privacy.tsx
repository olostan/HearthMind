import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { Camera, Pause, Policy, Privacy } from '../api/types';
import { MaskEditor } from '../components/MaskEditor';
import { ActionStatus, Card, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { getZone } from '../lib/format';

const DIMENSIONS: (keyof Policy)[] = ['capture', 'analysis', 'identity', 'audio', 'describe', 'export', 'cloud_text'];
const AFFECTED = ['privacy', 'cameras', 'timeline', 'asset', 'system'];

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
    {!admin && <p className="notice">{t('privacy.adminOnly')}</p>}
    <Loaded q={q}>{(p) => <>
      <PauseCard key={p.pause} current={p.pause} admin={admin} />
      <p>{p.cloud.enabled ? t('privacy.cloud.on') : t('privacy.cloud.off')}</p>
      {p.visitor_retention_hours != null && <p>{t('privacy.visitor', { hours: p.visitor_retention_hours })}</p>}
      <h2>{t('privacy.cameras')}</h2>
      {p.cameras.length === 0 ? <p>{t('privacy.noCameras')}</p> : <div className="grid">
        {p.cameras.map((c) => <CameraCard key={c.id} camera={c} admin={admin} />)}
      </div>}
      {admin && <AddCamera />}
    </>}</Loaded>
  </Page>;
}
