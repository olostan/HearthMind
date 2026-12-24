import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { Entity, List, ReviewItem } from '../api/types';
import { EvidenceSheet, Identity, useCategory } from '../components/domain';
import { ActionStatus, Field, Loaded, Page } from '../components/ui';
import { useI18n } from '../i18n';
import { useCorrection } from './Clip';

function Item({ item, entities }: { item: ReviewItem; entities: Entity[] }) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const [watch, setWatch] = useState(false);
  const correct = useCorrection();
  const assign = (entity_id: string | null) => correct.mutate({ type: 'identity', track_id: item.track_id, entity_id });
  return <li className="card">
    <h2>{category(item.category)} · {item.camera_name}</h2>
    <p>{dateTime(item.start)}</p>
    <button type="button" onClick={() => setWatch(true)}>▶ {t('review.watch')}</button>
    {watch && <EvidenceSheet ev={{ asset_id: item.asset_id, start_ms: 0, end_ms: 0, camera_name: item.camera_name, time: item.start }} onClose={() => setWatch(false)} />}
    {item.candidates.length > 0 && <>
      <h3>{t('review.candidates')}</h3>
      <ul className="plain row">{item.candidates.map((c, i) => <li key={i}>
        {c.entity_id
          ? <button type="button" onClick={() => assign(c.entity_id)}><Identity id={c} /></button>
          : <Identity id={c} />}
      </li>)}</ul>
    </>}
    <form className="row end" onSubmit={(e: FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      assign(String(new FormData(e.currentTarget).get('entity')) || null);
    }}>
      <Field label={t('correct.who')}><select name="entity" required>
        <option value="">—</option>
        {entities.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
      </select></Field>
      <button type="submit">{t('correct.apply')}</button>
    </form>
    <div className="row">
      <button type="button" onClick={() => assign(null)}>{t('review.keepUnknown')}</button>
      {item.candidates.filter((c) => c.entity_id && c.name).map((c) => <button key={c.entity_id} type="button"
        onClick={() => { correct.mutate({ type: 'reject_identity', track_id: item.track_id, entity_id: c.entity_id }); }}>
        {t('correct.reject', { name: c.name! })}
      </button>)}
    </div>
    <ActionStatus m={correct} ok={t('correct.saved')} />
  </li>;
}

export function Review() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['review'], queryFn: () => api<List<ReviewItem>>('/review') });
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  return <Page title={t('nav.review')}>
    <p>{t('review.intro')}</p>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('review.empty')}</p> : <ul className="plain grid">
      {l.items.map((i) => <Item key={i.track_id} item={i} entities={entities.data?.items ?? []} />)}
    </ul>}</Loaded>
  </Page>;
}
