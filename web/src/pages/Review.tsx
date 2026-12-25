import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Entity, List, ReviewItem } from '../api/types';
import { EvidenceSheet, Identity, useCategory } from '../components/domain';
import { ActionStatus, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { AFFECTED } from './Clip';

type Name = (ids: string[], entity: string | null) => void;
type People = (ids: string[]) => void;

// A group is named only as far as it is on screen; the rest appears afterwards.
const SHOWN = 12;

const fits = (item: ReviewItem, e: Entity) => (item.category === 'person' ? e.kind !== 'pet' : e.kind === 'pet');

/** The person cut out of one saved frame of the clip, with a small margin. */
function Picture({ item }: { item: ReviewItem }) {
  const [aspect, setAspect] = useState(0);
  const [tries, setTries] = useState(0);
  const b = item.picture;
  if (!b) return <span className="crop" />;
  const x = Math.max(0, b.x - b.w * 0.1), y = Math.max(0, b.y - b.h * 0.1);
  const w = Math.min(1 - x, b.w * 1.2), h = Math.min(1 - y, b.h * 1.2);
  const ratio = aspect ? (w * aspect) / h : 3 / 4;
  return <span className="crop" style={{ aspectRatio: ratio, width: `min(100%, ${Math.round(220 * ratio)}px)` }}>
    <img key={tries} src={`/api/v1/tracks/${item.track_id}/picture`} alt="" loading="lazy"
      // The server may have been restarting: ask again a few times.
      onError={() => { if (tries < 4) setTimeout(() => setTries(tries + 1), 2000 * (tries + 1)); }}
      onLoad={(e) => setAspect(e.currentTarget.naturalWidth / e.currentTarget.naturalHeight)}
      style={{ width: `${100 / w}%`, left: `${(-x / w) * 100}%`, top: `${(-y / h) * 100}%` }} />
  </span>;
}

function Item({ item, entities, name, people, busy, selected, toggle }: {
  item: ReviewItem; entities: Entity[]; name: Name; people: People; busy: boolean; selected: boolean; toggle: () => void;
}) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const [watch, setWatch] = useState(false);
  const label = `${category(item.category)} · ${item.camera_name} · ${dateTime(item.start)}`;
  return <li className="card person">
    <button type="button" className="shot" onClick={() => setWatch(true)} aria-label={`${t('review.watch')}: ${label}`}>
      <Picture item={item} />
    </button>
    {watch && <EvidenceSheet ev={{ asset_id: item.asset_id, start_ms: 0, end_ms: 0, camera_name: item.camera_name, time: item.start }} onClose={() => setWatch(false)} />}
    <label className="check"><input type="checkbox" checked={selected} onChange={toggle} /><span>{label}</span></label>
    {item.candidates.map((c, i) => <Identity key={i} id={c} />)}
    <div className="row names">
      {entities.filter((e) => fits(item, e)).map((e) => <button key={e.id} type="button" disabled={busy} onClick={() => name([item.track_id], e.id)}>{e.name}</button>)}
      {item.category !== 'person' && <button type="button" disabled={busy} onClick={() => people([item.track_id])}>{t('review.isPerson')}</button>}
      <button type="button" className="link" disabled={busy} onClick={() => name([item.track_id], null)}>{t('review.keepUnknown')}</button>
    </div>
  </li>;
}

function Queue({ items, entities }: { items: ReviewItem[]; entities: Entity[] }) {
  const { t } = useI18n();
  // Grouped pictures start selected and single ones do not; this holds the exceptions.
  const [flipped, setFlipped] = useState<ReadonlySet<string>>(new Set());
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const send = useAction((v: { ids: string[]; entity: string | null }) =>
    api('/corrections/batch', { method: 'POST', body: { track_ids: v.ids, entity_id: v.entity } }), AFFECTED);
  const name: Name = (ids, entity) => send.mutate({ ids, entity });
  const correct = useAction((ids: string[]) => api('/corrections/batch', { method: 'POST', body: { track_ids: ids, category: 'person' } }), AFFECTED);
  const people: People = (ids) => correct.mutate(ids);
  const suggestion = (i: ReviewItem) => entities.find((e) => e.id === i.candidates[0]?.entity_id && fits(i, e));
  const unsuggested = items.filter((i) => !suggestion(i));
  const groups = [...new Set(unsuggested.map((i) => i.group).filter(Boolean))]
    .map((key) => ({ key, members: unsuggested.filter((i) => i.group === key) }))
    .filter((g) => g.members.length > 1);
  const grouped = new Set(groups.flatMap((g) => g.members.map((i) => i.track_id)));
  const singles = unsuggested.filter((i) => !grouped.has(i.track_id));
  const selected = (i: ReviewItem) => (Boolean(suggestion(i)) || grouped.has(i.track_id)) !== flipped.has(i.track_id);
  const toggle = (id: string) => setFlipped((s) => { const n = new Set(s); if (!n.delete(id)) n.add(id); return n; });
  const cards = (list: ReviewItem[]) => <ul className="plain grid people">
    {list.map((i) => <Item key={i.track_id} item={i} entities={entities} name={name} people={people} busy={send.isPending || correct.isPending}
      selected={selected(i)} toggle={() => toggle(i.track_id)} />)}
  </ul>;
  const visible = (key: string, list: ReviewItem[]) => (expanded.has(key) ? list : list.slice(0, SHOWN));
  const more = (key: string, list: ReviewItem[]) => visible(key, list).length < list.length &&
    <button type="button" onClick={() => setExpanded((s) => new Set(s).add(key))}>{t('review.showAll', { n: list.length })}</button>;
  const choices = (chosen: ReviewItem[], label: string) => <div className="row bulk" role="group" aria-label={label}>
    <strong>{label}</strong>
    {entities.filter((e) => chosen.length > 0 && chosen.every((i) => fits(i, e))).map((e) =>
      <button key={e.id} type="button" disabled={send.isPending} onClick={() => name(chosen.map((i) => i.track_id), e.id)}>{e.name}</button>)}
    {chosen.length > 0 && chosen.every((i) => i.category !== 'person') &&
      <button type="button" disabled={correct.isPending} onClick={() => people(chosen.map((i) => i.track_id))}>{t('review.arePeople')}</button>}
    <button type="button" disabled={send.isPending || chosen.length === 0} onClick={() => name(chosen.map((i) => i.track_id), null)}>{t('review.keepUnknown')}</button>
  </div>;
  const chosenSingles = singles.filter(selected);
  return <>
    <ActionStatus m={send} ok={t('correct.saved')} />
    <ActionStatus m={correct} ok={t('correct.saved')} />
    {entities.map((e) => {
      const group = items.filter((i) => suggestion(i)?.id === e.id);
      if (group.length === 0) return null;
      const shown = visible(e.id, group);
      const ids = shown.filter(selected).map((i) => i.track_id);
      return <section key={e.id} aria-label={t('review.looks', { name: e.name })}>
        <h2>{t('review.looks', { name: e.name })}</h2>
        {cards(shown)}
        {more(e.id, group)}
        <div className="row bulk">
          <button type="button" className="primary" disabled={send.isPending || ids.length === 0} onClick={() => name(ids, e.id)}>
            {t('review.confirm', { n: ids.length, name: e.name })}
          </button>
        </div>
      </section>;
    })}
    {groups.map((g, n) => {
      const shown = visible(g.key, g.members);
      const title = t('review.group', { n: n + 1, count: g.members.length });
      return <section key={g.key} aria-label={title}>
        <h2>{title}</h2>
        {cards(shown)}
        {more(g.key, g.members)}
        {choices(shown.filter(selected), t('review.selected', { n: shown.filter(selected).length }))}
      </section>;
    })}
    {singles.length > 0 && <section aria-label={t('review.singles')}>
      <h2>{t('review.singles')}</h2>
      {cards(singles)}
      {chosenSingles.length > 0 && choices(chosenSingles, t('review.selected', { n: chosenSingles.length }))}
    </section>}
  </>;
}

export function Review() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['review'], queryFn: () => api<List<ReviewItem>>('/review') });
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  return <Page title={t('nav.review')}>
    <p>{t('review.intro')}</p>
    <Loaded q={entities}>{(people) => <>
      {people.items.length === 0 && <p className="notice">{t('review.addFirst')} <Link to="/people">{t('nav.people')}</Link></p>}
      <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('review.empty')}</p> : <Queue items={l.items} entities={people.items} />}</Loaded>
    </>}</Loaded>
  </Page>;
}
