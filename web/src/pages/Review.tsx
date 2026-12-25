import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Entity, List, ReviewItem } from '../api/types';
import { EvidenceSheet, Identity, useCategory } from '../components/domain';
import { ActionStatus, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { AFFECTED } from './Clip';

type Name = (ids: string[], entity: string | null) => void;
type People = (ids: string[]) => void;

// A group is named only as far as it is on screen; the rest appears afterwards.
const SHOWN = 12;

const fits = (item: ReviewItem, e: Entity) => (item.category === 'person' ? e.kind !== 'pet' : e.kind === 'pet');

/** The person cut out of one saved frame of the clip. */
function Picture({ item }: { item: ReviewItem }) {
  const [tries, setTries] = useState(0);
  if (!item.picture) return <span className="crop" />;
  return <img key={tries} className="crop" src={`/api/v1/tracks/${item.track_id}/picture?v=2&try=${tries}`} alt="" loading="lazy"
    /* The server may have been restarting: ask again a few times. */
    onError={() => { if (tries < 4) setTimeout(() => setTries(tries + 1), 2000 * (tries + 1)); }} />;
}

const HOLD_MS = 450;

/** A small picture: a tap selects it, holding (or a right click) enlarges it. */
function Thumb({ item, n, on, toggle, enlarge }: { item: ReviewItem; n: number; on: boolean; toggle: () => void; enlarge: () => void }) {
  const { t } = useI18n();
  const timer = useRef(0);
  const held = useRef(false);
  const start = useRef({ x: 0, y: 0 });
  const stop = () => window.clearTimeout(timer.current);
  useEffect(() => stop, []);
  return <button type="button" aria-pressed={on} aria-label={t('review.picture', { n })}
    onPointerDown={(e) => {
      held.current = false;
      if (e.button !== 0) return;
      start.current = { x: e.clientX, y: e.clientY };
      timer.current = window.setTimeout(() => { held.current = true; enlarge(); }, HOLD_MS);
    }}
    // A finger that moves is scrolling, not holding.
    onPointerMove={(e) => { if (Math.hypot(e.clientX - start.current.x, e.clientY - start.current.y) > 10) stop(); }}
    onPointerUp={stop} onPointerCancel={stop} onPointerLeave={stop}
    onContextMenu={(e) => { e.preventDefault(); stop(); held.current = true; enlarge(); }}
    onClick={() => { if (!held.current) toggle(); held.current = false; }}><Picture item={item} /></button>;
}

// A visit is one subject coming and going: all its pictures are named at once.
type Visit = ReviewItem[];

// The picture shown large: a suggested one first, then the biggest.
const clearest = (v: Visit) => v.reduce((best, i) => (area(i) > area(best) ? i : best));
const area = (i: ReviewItem) => (i.candidates.length ? 1 : 0) + (i.picture ? i.picture.w * i.picture.h : 0);

function Item({ visit, entities, name, people, busy, selected, toggle, confirm }: {
  visit: Visit; entities: Entity[]; name: Name; people: People; busy: boolean; selected: (i: ReviewItem) => boolean; toggle: (ids: string[], on: boolean) => void; confirm?: ReactNode;
}) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const item = clearest(visit);
  const [watch, setWatch] = useState<ReviewItem | null>(null);
  const [large, setLarge] = useState<number | null>(null);
  const zoomed = large === null ? undefined : visit[large];
  const first = visit.reduce((a, b) => ((b.start ?? '') < (a.start ?? '') ? b : a));
  const label = `${category(item.category)} · ${item.camera_name} · ${dateTime(first.start)}`;
  const chosen = visit.filter(selected).map((i) => i.track_id);
  return <li className="card person">
    <button type="button" className="shot" onClick={() => setWatch(item)} aria-label={`${t('review.watch')}: ${label}`}>
      <Picture item={item} />
    </button>
    {watch && <EvidenceSheet ev={{ asset_id: watch.asset_id, start_ms: 0, end_ms: 0, camera_name: watch.camera_name, time: watch.start }} onClose={() => setWatch(null)} />}
    <label className="check"><input type="checkbox" checked={chosen.length > 0} onChange={() => toggle(visit.map((i) => i.track_id), chosen.length === 0)} /><span>{label}</span></label>
    {visit.length > 1 && <>
      <p className="muted">{t('review.visit', { n: chosen.length, total: visit.length })}</p>
      <div className="strip">
        {visit.map((i, n) => <Thumb key={i.track_id} item={i} n={n + 1} on={selected(i)}
          toggle={() => toggle([i.track_id], !selected(i))} enlarge={() => setLarge(n)} />)}
      </div>
      {zoomed && <Modal title={`${t('review.picture', { n: large! + 1 })} / ${visit.length}`} onClose={() => setLarge(null)}>
        <div className="zoom"><Picture key={zoomed.track_id} item={zoomed} /></div>
        <p>{zoomed.camera_name} · {dateTime(zoomed.start)}</p>
        <label className="check"><input type="checkbox" checked={selected(zoomed)} onChange={() => toggle([zoomed.track_id], !selected(zoomed))} /><span>{t('review.include')}</span></label>
        <div className="row">
          <button type="button" disabled={large === 0} onClick={() => setLarge(large! - 1)}>{t('review.previous')}</button>
          <button type="button" disabled={large === visit.length - 1} onClick={() => setLarge(large! + 1)}>{t('review.next')}</button>
          <button type="button" className="link" onClick={() => { setLarge(null); setWatch(zoomed); }}>{t('review.watch')}</button>
        </div>
      </Modal>}
    </>}
    {item.candidates.map((c, i) => <Identity key={i} id={c} />)}
    <div className="row names">
      {entities.filter((e) => visit.every((i) => fits(i, e))).map((e) => <button key={e.id} type="button" disabled={busy || chosen.length === 0} onClick={() => name(chosen, e.id)}>{e.name}</button>)}
      {item.category !== 'person' && <button type="button" disabled={busy || chosen.length === 0} onClick={() => people(chosen)}>{t('review.isPerson')}</button>}
      <button type="button" className="link" disabled={busy || chosen.length === 0} onClick={() => name(chosen, null)}>{t('review.keepUnknown')}</button>
    </div>
    {confirm}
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
  // Weak suggestions are not preselected: one tap must not confirm a guess.
  const sure = (i: ReviewItem) => Boolean(suggestion(i)) && (i.candidates[0]!.certainty === 'likely' || i.candidates[0]!.confidence >= 0.7);
  const visits: Visit[] = [...new Set(items.map((i) => i.visit || i.track_id))].map((k) => items.filter((i) => (i.visit || i.track_id) === k));
  const nameOf = (v: Visit) => v.map(suggestion).find(Boolean);
  const unsuggested = visits.filter((v) => !nameOf(v));
  const groupOf = (v: Visit) => v.find((i) => i.group)?.group;
  const groups = [...new Set(unsuggested.map(groupOf).filter(Boolean))]
    .map((key) => ({ key: key!, members: unsuggested.filter((v) => groupOf(v) === key) }))
    .filter((g) => g.members.length > 1);
  const singles = unsuggested.filter((v) => !groups.some((g) => g.members.includes(v)));
  // A visit starts selected when one of its pictures is a sure suggestion, or
  // when it looks like something else; this holds the exceptions.
  const preset = new Set(visits.filter((v) => v.some(sure) || (!nameOf(v) && !singles.includes(v))).flat().map((i) => i.track_id));
  const selected = (i: ReviewItem) => preset.has(i.track_id) !== flipped.has(i.track_id);
  const toggle = (ids: string[], on: boolean) => setFlipped((s) => {
    const n = new Set(s);
    for (const id of ids) if (preset.has(id) === on) n.delete(id); else n.add(id);
    return n;
  });
  const cards = (list: Visit[], confirm?: ReactNode) => <ul className="plain grid people">
    {list.map((v) => <Item key={v[0]!.track_id} visit={v} entities={entities} name={name} people={people} busy={send.isPending || correct.isPending}
      selected={selected} toggle={toggle} confirm={confirm} />)}
  </ul>;
  const visible = (key: string, list: Visit[]) => (expanded.has(key) ? list : list.slice(0, SHOWN));
  const more = (key: string, list: Visit[]) => visible(key, list).length < list.length &&
    <button type="button" onClick={() => setExpanded((s) => new Set(s).add(key))}>{t('review.showAll', { n: list.length })}</button>;
  const choices = (chosen: ReviewItem[], label: string) => <div className="row bulk" role="group" aria-label={label}>
    <strong>{label}</strong>
    {entities.filter((e) => chosen.length > 0 && chosen.every((i) => fits(i, e))).map((e) =>
      <button key={e.id} type="button" disabled={send.isPending} onClick={() => name(chosen.map((i) => i.track_id), e.id)}>{e.name}</button>)}
    {chosen.length > 0 && chosen.every((i) => i.category !== 'person') &&
      <button type="button" disabled={correct.isPending} onClick={() => people(chosen.map((i) => i.track_id))}>{t('review.arePeople')}</button>}
    <button type="button" disabled={send.isPending || chosen.length === 0} onClick={() => name(chosen.map((i) => i.track_id), null)}>{t('review.keepUnknown')}</button>
  </div>;
  const chosenSingles = singles.flat().filter(selected);
  return <>
    <ActionStatus m={send} ok={t('correct.saved')} />
    <ActionStatus m={correct} ok={t('correct.saved')} />
    {entities.map((e) => {
      const group = visits.filter((v) => nameOf(v)?.id === e.id);
      if (group.length === 0) return null;
      const shown = visible(e.id, group);
      const ids = shown.flat().filter(selected).map((i) => i.track_id);
      const bar = <div className="row bulk">
        <button type="button" className="primary" disabled={send.isPending || ids.length === 0} onClick={() => name(ids, e.id)}>
          {t('review.confirm', { n: ids.length, name: e.name })}
        </button>
      </div>;
      // With one card the button belongs inside it; with several, below them all.
      const alone = group.length === 1;
      return <section key={e.id} aria-label={t('review.looks', { name: e.name })}>
        <h2>{t('review.looks', { name: e.name })}</h2>
        {cards(shown, alone ? bar : undefined)}
        {more(e.id, group)}
        {!alone && bar}
      </section>;
    })}
    {groups.map((g, n) => {
      const shown = visible(g.key, g.members);
      const title = t('review.group', { n: n + 1, count: g.members.flat().length });
      return <section key={g.key} aria-label={title}>
        <h2>{title}</h2>
        {cards(shown)}
        {more(g.key, g.members)}
        {choices(shown.flat().filter(selected), t('review.selected', { n: shown.flat().filter(selected).length }))}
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
