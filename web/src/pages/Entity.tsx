import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useNavigate, useParams } from 'react-router';
import { api } from '../api/client';
import type { EntityDetail, Restrictions, Sample } from '../api/types';
import { ActionStatus, Card, ConfirmButton, Field, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { atTime, offset, percent, today } from '../lib/format';

// Forgetting, restricting and sample removal change what answers may say.
const AFFECTED = ['entity', 'entities', 'timeline', 'asset', 'review', 'state', 'episodes', 'episode', 'search', 'digest', 'transparency', 'chat-sessions', 'insights', 'patterns'];

function RestrictionsCard({ entity: e, admin }: { entity: EntityDetail; admin: boolean }) {
  const { t } = useI18n();
  const current: Restrictions = e.restrictions ?? { no_identify: false, no_routines: false };
  // null: nothing edited, show what the server has.
  const [draft, setForm] = useState<Restrictions | null>(null);
  const form = draft ?? current;
  const [asking, setAsking] = useState(false);
  const save = useAction((body: Restrictions) => api(`/entities/${e.id}/restrictions`, { method: 'PUT', body }), AFFECTED);
  const apply = () => save.mutate(form, { onSuccess: () => setForm(null) });
  const destroys = form.no_identify && !current.no_identify;
  const changed = form.no_identify !== current.no_identify || form.no_routines !== current.no_routines;
  return <Card title={t('entity.restrictions')}>
    <form onSubmit={(ev) => { ev.preventDefault(); if (destroys) setAsking(true); else apply(); }}>
      <fieldset disabled={!admin || save.isPending}>
        <legend>{t('entity.restrictions.legend', { name: e.name })}</legend>
        <label className="check">
          <input type="checkbox" checked={form.no_identify} onChange={(ev) => setForm({ ...form, no_identify: ev.target.checked })} />
          <span>{t('entity.noIdentify')}</span>
        </label>
        <p className="muted">{t('entity.noIdentify.help')}</p>
        <label className="check">
          <input type="checkbox" checked={form.no_routines} onChange={(ev) => setForm({ ...form, no_routines: ev.target.checked })} />
          <span>{t('entity.noRoutines')}</span>
        </label>
      </fieldset>
      {admin ? <button type="submit" className="primary" disabled={!changed || save.isPending}>{t('entity.restrictions.save')}</button>
        : <p className="muted">{t('privacy.adminOnly')}</p>}
    </form>
    <ActionStatus m={save} ok={t('common.accepted')} />
    {asking && <Modal title={t('entity.noIdentify')} onClose={() => setAsking(false)}>
      <p>{t('entity.noIdentify.confirm', { name: e.name, n: e.samples })}</p>
      <div className="row">
        <button type="button" className="danger" onClick={() => { setAsking(false); apply(); }}>{t('entity.noIdentify.yes')}</button>
        <button type="button" onClick={() => setAsking(false)}>{t('common.cancel')}</button>
      </div>
    </Modal>}
  </Card>;
}

function Samples({ entity, items, admin }: { entity: string; items: Sample[]; admin: boolean }) {
  const { t, dateTime } = useI18n();
  const remove = useAction((id: string) => api(`/entities/${entity}/samples/${id}`, { method: 'DELETE' }), AFFECTED);
  return <Card title={t('entity.samples')}>
    <p className="muted">{t('entity.samples.help')}</p>
    {items.length === 0 ? <p>{t('entity.samples.empty')}</p> : <ul className="plain">
      {items.map((s) => {
        const kind = s.kind === 'face' || s.kind === 'body' || s.kind === 'pet' ? t(`sample.${s.kind}`) : s.kind;
        const when = dateTime(s.time || null);
        return <li key={s.id} className="item">
          <Link to={`/clips/${s.asset_id}?t=${s.start_ms}`}>{when} · {s.camera_name}</Link>
          <span className="muted"> · {kind} · {offset(s.start_ms)}–{offset(s.end_ms)}</span>
          {admin && <div>
            <ConfirmButton danger label={t('entity.sample.remove')} message={t('entity.sample.confirm', { when, camera: s.camera_name })}
              disabled={remove.isPending} onConfirm={() => remove.mutate(s.id)} />
          </div>}
        </li>;
      })}
    </ul>}
    <ActionStatus m={remove} ok={t('common.accepted')} />
  </Card>;
}

function LocationCard({ entity: e }: { entity: EntityDetail }) {
  const { t, dateTime } = useI18n();
  const [form, setForm] = useState(0);
  const save = useAction((body: unknown) => api(`/entities/${e.id}/location`, { method: 'POST', body }).then(() => setForm((n) => n + 1)), AFFECTED);
  function submit(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    const f = new FormData(ev.currentTarget);
    const location = String(f.get('location')).trim(), date = String(f.get('date')), time = String(f.get('time'));
    if (!location) return;
    // Neither given means "now", which the server fills in.
    save.mutate({ location, ...(date || time ? { at: atTime(date || today(), time || '12:00') } : {}) });
  }
  const stated = e.stated_locations ?? [];
  return <Card title={t('entity.location')}>
    <p className="muted">{t('entity.location.help')}</p>
    <form key={form} onSubmit={submit}>
      <Field label={t('entity.location.where')}><input name="location" required maxLength={80} /></Field>
      <div className="row">
        <Field label={t('entity.location.date')}><input type="date" name="date" max={today()} /></Field>
        <Field label={t('entity.location.time')}><input type="time" name="time" /></Field>
      </div>
      <button type="submit" className="primary" disabled={save.isPending}>{t('entity.location.save')}</button>
    </form>
    <ActionStatus m={save} ok={t('entity.location.saved')} />
    {stated.length > 0 && <ul className="plain">
      {stated.map((s, i) => <li key={i} className="item">
        <span className="origin origin-user_said">{t('origin.user_said')}</span> {s.location}
        <span className="muted block">{dateTime(s.time)} · {t('entity.location.by', { author: s.author })}</span>
      </li>)}
    </ul>}
  </Card>;
}

function PromoteCard({ entity: e }: { entity: EntityDetail }) {
  const { t } = useI18n();
  const [name, setName] = useState(e.name);
  const promote = useAction(() => api(`/entities/${e.id}/promote`, { method: 'POST', body: { name: name.trim() } }), AFFECTED);
  return <Card title={t('entity.promote')}>
    <p className="muted">{t('entity.promote.help')}</p>
    <Field label={t('people.name')}><input value={name} maxLength={80} onChange={(ev) => setName(ev.target.value)} /></Field>
    <ConfirmButton label={t('entity.promote')} message={t('entity.promote.confirm', { name: name.trim() || e.name })}
      disabled={promote.isPending} onConfirm={() => promote.mutate()} />
    <ActionStatus m={promote} ok={t('common.accepted')} />
  </Card>;
}

function Detail({ entity: e }: { entity: EntityDetail }) {
  const { t, dateTime } = useI18n();
  const { admin } = useSession();
  const navigate = useNavigate();
  const forget = useAction(() => api(`/entities/${e.id}/forget`, { method: 'POST' }).then(() => navigate('/people')), AFFECTED.filter((k) => k !== 'entity'));
  const samples = e.sample_list ?? [];
  return <>
    <Card>
      <h2>{e.name}</h2>
      <p className="muted">{t(`kind.${e.kind}`)} {e.aliases?.join(', ')}</p>
      {admin && <ConfirmButton danger label={t('people.forget')} message={t('people.forget.confirm', { name: e.name })} onConfirm={() => forget.mutate()} />}
      <ActionStatus m={forget} ok={t('common.accepted')} />
    </Card>
    <div className="columns">
      <div>
        <LocationCard entity={e} />
        <Card title={t('people.sightings')}>
          {e.sightings.length === 0 ? <p>{t('people.noSightings')}</p> : <ul className="plain">
            {e.sightings.map((s, i) => <li key={i} className="item">
              <span className={`origin origin-${s.certainty === 'confirmed' ? 'user_said' : 'inferred'}`}>
                {t(s.certainty === 'confirmed' ? 'origin.user_said' : 'origin.inferred')}
              </span>{' '}
              <Link to={`/clips/${s.asset_id}`}>{dateTime(s.start)} · {s.camera_name}</Link>
              <span className="muted"> · {t(`certainty.${s.certainty}`)}{s.certainty === 'confirmed' ? '' : ` ${percent(s.confidence)}`}</span>
            </li>)}
          </ul>}
        </Card>
      </div>
      <div>
        {admin && e.kind === 'visitor' && <PromoteCard entity={e} />}
        <RestrictionsCard entity={e} admin={admin} />
        <Samples entity={e.id} items={samples} admin={admin} />
      </div>
    </div>
  </>;
}

export function EntityPage() {
  const { id = '' } = useParams();
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['entity', id], queryFn: () => api<EntityDetail>(`/entities/${id}`) });
  return <Page title={t('nav.people')}>
    <Loaded q={q}>{(e) => <Detail key={e.id} entity={e} />}</Loaded>
  </Page>;
}
