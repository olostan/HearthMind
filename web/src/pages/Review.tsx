import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Entity, List, ReviewItem } from '../api/types';
import { EvidenceSheet, Identity, useCategory } from '../components/domain';
import { ActionStatus, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { AFFECTED } from './Clip';

/** What to say about some sightings: what they are, who they are, or both. */
type Answer = (ids: string[], a: { category?: string; entity?: string | null }) => void;

// A group is named only as far as it is on screen; the rest appears afterwards.
const SHOWN = 12;

const fits = (item: ReviewItem, e: Entity) => (item.category === 'person' ? e.kind !== 'pet' : e.kind === 'pet');

/** Every answer there is for these sightings, one tap each. */
function Answers({ items, entities, answer }: { items: ReviewItem[]; entities: Entity[]; answer: Answer; }) {
  const { t } = useI18n();
  const ids = items.map((i) => i.track_id);
  const off = ids.length === 0;
  const person = items.every((i) => i.category === 'person');
  const pet = items.every((i) => i.category !== 'person');
  // A cat taken for a person is named in the same tap that corrects it.
  const offered = entities.filter((e) => items.every((i) => fits(i, e)) || (person && e.kind === 'pet'));
  return <>
    {offered.map((e) => <button key={e.id} type="button" disabled={off}
      onClick={() => answer(ids, { category: person && e.kind === 'pet' ? 'cat' : undefined, entity: e.id })}>{e.name}</button>)}
    {person && <button type="button" disabled={off} onClick={() => answer(ids, { category: 'cat' })}>{t('review.isPet')}</button>}
    {pet && <button type="button" disabled={off} onClick={() => answer(ids, { category: 'person' })}>{t(ids.length > 1 ? 'review.arePeople' : 'review.isPerson')}</button>}
    <button type="button" disabled={off} onClick={() => answer(ids, { category: 'object' })}>{t('review.nobody')}</button>
    <button type="button" className="quiet" disabled={off} onClick={() => answer(ids, { entity: null })}>{t('review.keepUnknown')}</button>
  </>;
}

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

function Item({ visit, entities, answer, kept, keep, ticked, tick, confirm }: {
  visit: Visit; entities: Entity[]; answer: Answer;
  kept: (i: ReviewItem) => boolean; keep: (i: ReviewItem) => void; ticked: boolean; tick?: () => void; confirm?: ReactNode;
}) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const item = clearest(visit);
  const [watch, setWatch] = useState<ReviewItem | null>(null);
  const [large, setLarge] = useState<number | null>(null);
  const zoomed = large === null ? undefined : visit[large];
  const first = visit.reduce((a, b) => ((b.start ?? '') < (a.start ?? '') ? b : a));
  const label = `${category(item.category)} · ${item.camera_name} · ${dateTime(first.start)}`;
  // The buttons on a card are about its pictures, ticked or not.
  const chosen = visit.filter(kept);
  return <li className="card person">
    <button type="button" className="shot" onClick={() => setWatch(item)} aria-label={`${t('review.watch')}: ${label}`}>
      <Picture item={item} />
    </button>
    {watch && <EvidenceSheet ev={{ asset_id: watch.asset_id, start_ms: 0, end_ms: 0, camera_name: watch.camera_name, time: watch.start }} onClose={() => setWatch(null)} />}
    {tick ? <label className="check"><input type="checkbox" checked={ticked} onChange={tick} /><span>{label}</span></label>
      : <p>{label}</p>}
    {visit.length > 1 && <>
      <p className="muted">{t('review.visit', { n: chosen.length, total: visit.length })}</p>
      <div className="strip">
        {visit.map((i, n) => <Thumb key={i.track_id} item={i} n={n + 1} on={kept(i)}
          toggle={() => keep(i)} enlarge={() => setLarge(n)} />)}
      </div>
      {zoomed && <Modal title={`${t('review.picture', { n: large! + 1 })} / ${visit.length}`} onClose={() => setLarge(null)}>
        <div className="zoom"><Picture key={zoomed.track_id} item={zoomed} /></div>
        <p>{zoomed.camera_name} · {dateTime(zoomed.start)}</p>
        <label className="check"><input type="checkbox" checked={kept(zoomed)} onChange={() => keep(zoomed)} /><span>{t('review.include')}</span></label>
        <div className="row">
          <button type="button" disabled={large === 0} onClick={() => setLarge(large! - 1)}>{t('review.previous')}</button>
          <button type="button" disabled={large === visit.length - 1} onClick={() => setLarge(large! + 1)}>{t('review.next')}</button>
          <button type="button" className="quiet" onClick={() => { setLarge(null); answer([zoomed.track_id], { entity: null }); }}>{t('review.keepUnknown')}</button>
          <button type="button" className="link" onClick={() => { setLarge(null); setWatch(zoomed); }}>{t('review.watch')}</button>
        </div>
      </Modal>}
    </>}
    {item.labelled && <p><strong>{t('review.youSaid', { name: item.labelled })}</strong></p>}
    {item.candidates.map((c, i) => <Identity key={i} id={c} />)}
    <div className="row names">
      <Answers items={chosen} entities={entities} answer={answer} />
    </div>
    {confirm}
  </li>;
}

function Queue({ items, entities, automaticCount }: { items: ReviewItem[]; entities: Entity[]; automaticCount: number }) {
  const { t } = useI18n();
  // Cards with a suggestion or a lookalike start ticked for the buttons under
  // their section; these hold the exceptions, and the pictures left out.
  const [flipped, setFlipped] = useState<ReadonlySet<string>>(new Set());
  const [out, setOut] = useState<ReadonlySet<string>>(new Set());
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const send = useAction(async (v: { ids: string[]; category?: string; entity?: string | null }) => {
    // The server takes at most 200 at a time.
    for (let at = 0; at < v.ids.length; at += 200) {
      const track_ids = v.ids.slice(at, at + 200);
      if (v.category) await api('/corrections/batch', { method: 'POST', body: { track_ids, category: v.category } });
      if (v.entity !== undefined) await api('/corrections/batch', { method: 'POST', body: { track_ids, entity_id: v.entity } });
    }
  }, AFFECTED);
  // Saving takes a few seconds, because everything else is matched again. What
  // was answered leaves the page at once, so the next card can be done meanwhile.
  const [saving, setSaving] = useState<ReadonlySet<string>>(new Set());
  const answer: Answer = (ids, a) => {
    setSaving((s) => new Set([...s, ...ids]));
    // A failure is shown by the status line, and the pictures come back.
    send.mutateAsync({ ids, ...a }).catch(() => {}).finally(() => setSaving((s) => new Set([...s].filter((id) => !ids.includes(id)))));
  };
  const all = items.filter((i) => !saving.has(i.track_id));
  // Those already named are many and rarely wanted: fetched when opened.
  const [showAuto, setShowAuto] = useState(false);
  const autoQuery = useQuery({ queryKey: ['review', 'auto'], queryFn: () => api<List<ReviewItem>>('/review?named=auto'), enabled: showAuto });
  const automatic = (autoQuery.data?.items ?? []).filter((i) => !saving.has(i.track_id));
  const suggestion = (i: ReviewItem) => entities.find((e) => e.id === i.candidates[0]?.entity_id && fits(i, e));
  // Weak suggestions are not preselected: one tap must not confirm a guess.
  const sure = (i: ReviewItem) => Boolean(suggestion(i)) && (i.candidates[0]!.certainty === 'likely' || i.candidates[0]!.confidence >= 0.7);
  const visitsOf = (list: ReviewItem[]) => [...new Set(list.map((i) => i.visit || i.track_id))].map((k) => list.filter((i) => (i.visit || i.track_id) === k));
  const visits: Visit[] = visitsOf(all);
  const nameOf = (v: Visit) => v.map(suggestion).find(Boolean);
  const unsuggested = visits.filter((v) => !nameOf(v));
  const groupOf = (v: Visit) => v.find((i) => i.group)?.group;
  const groups = [...new Set(unsuggested.map(groupOf).filter(Boolean))]
    .map((key) => ({ key: key!, members: unsuggested.filter((v) => groupOf(v) === key) }))
    .filter((g) => g.members.length > 1);
  const singles = unsuggested.filter((v) => !groups.some((g) => g.members.includes(v)));
  const preset = new Set(visits.filter((v) => v.some(sure) || (!nameOf(v) && !singles.includes(v))).map((v) => v[0]!.track_id));
  const ticked = (v: Visit) => preset.has(v[0]!.track_id) !== flipped.has(v[0]!.track_id);
  const flip = (set: ReadonlySet<string>, id: string) => { const n = new Set(set); if (!n.delete(id)) n.add(id); return n; };
  const kept = (i: ReviewItem) => !out.has(i.track_id);
  const chosenOf = (list: Visit[]) => list.filter(ticked).flat().filter(kept);
  const cards = (list: Visit[], confirm?: ReactNode) => <ul className="plain grid people">
    {list.map((v) => <Item key={v[0]!.track_id} visit={v} entities={entities} answer={answer}
      kept={kept} keep={(i) => setOut((s) => flip(s, i.track_id))} ticked={ticked(v)} tick={() => setFlipped((s) => flip(s, v[0]!.track_id))} confirm={confirm} />)}
  </ul>;
  const visible = (key: string, list: Visit[]) => (expanded.has(key) ? list : list.slice(0, SHOWN));
  const more = (key: string, list: Visit[]) => visible(key, list).length < list.length &&
    <button type="button" onClick={() => setExpanded((s) => new Set(s).add(key))}>{t('review.showAll', { n: list.length })}</button>;
  const choices = (chosen: ReviewItem[], label: string) => <div className="row bulk" role="group" aria-label={label}>
    <strong>{label}</strong>
    <Answers items={chosen} entities={entities} answer={answer} />
  </div>;
  const chosenSingles = chosenOf(singles);
  return <>
    <div className="saving" aria-live="polite">
      {saving.size > 0 ? <p className="notice">{t('review.saving', { n: saving.size })}</p> : <ActionStatus m={send} ok={t('correct.saved')} />}
    </div>
    {entities.map((e) => {
      const group = visits.filter((v) => nameOf(v)?.id === e.id);
      if (group.length === 0) return null;
      // One card for everything suggested as this person: look, leave out what
      // is wrong, confirm once.
      const all = group.flat().sort((x, y) => (x.start ?? '').localeCompare(y.start ?? ''));
      const ids = all.filter(kept).map((i) => i.track_id);
      return <section key={e.id} aria-label={t('review.looks', { name: e.name })}>
        <h2>{t('review.looks', { name: e.name })}</h2>
        <ul className="plain grid people">
          <Item visit={all} entities={entities} answer={answer} kept={kept} keep={(i) => setOut((s) => flip(s, i.track_id))} ticked
            confirm={<div className="row bulk">
              <button type="button" className="primary" disabled={ids.length === 0} onClick={() => answer(ids, { entity: e.id })}>
                {t('review.confirm', { n: ids.length, name: e.name })}
              </button>
            </div>} />
        </ul>
      </section>;
    })}
    {groups.map((g, n) => {
      const shown = visible(g.key, g.members);
      const title = t('review.group', { n: n + 1, count: g.members.flat().length });
      return <section key={g.key} aria-label={title}>
        <h2>{title}</h2>
        {cards(shown)}
        {more(g.key, g.members)}
        {choices(chosenOf(shown), t('review.selected', { n: chosenOf(shown).length }))}
      </section>;
    })}
    {singles.length > 0 && <section aria-label={t('review.singles')}>
      <h2>{t('review.singles')}</h2>
      {cards(singles)}
      {chosenSingles.length > 0 && choices(chosenSingles, t('review.selected', { n: chosenSingles.length }))}
    </section>}
    {automaticCount > 0 && <details onToggle={(e) => setShowAuto(e.currentTarget.open)}>
      <summary>{t('review.auto', { n: automaticCount })}</summary>
      <p className="muted">{t('review.autoNote')}</p>
      {showAuto && <Loaded q={autoQuery}>{() => <>
        {cards(visible('auto', visitsOf(automatic)))}
        {more('auto', visitsOf(automatic))}
      </>}</Loaded>}
    </details>}
  </>;
}

/** Labels worth a second look. Finding them takes a while, so only on request. */
function Doubts({ entities }: { entities: Entity[] }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ['doubts'], queryFn: () => api<List<ReviewItem>>('/review/doubts'), enabled: open });
  const send = useAction(async (v: { ids: string[]; category?: string; entity?: string | null }) => {
    if (v.category) await api('/corrections/batch', { method: 'POST', body: { track_ids: v.ids, category: v.category } });
    if (v.entity !== undefined) await api('/corrections/batch', { method: 'POST', body: { track_ids: v.ids, entity_id: v.entity } });
  }, [...AFFECTED, 'doubts']);
  return <section aria-label={t('review.doubts')}>
    <h2>{t('review.doubts')}</h2>
    <p className="muted">{t('review.doubtsNote')}</p>
    {!open ? <button type="button" onClick={() => setOpen(true)}>{t('review.findDoubts')}</button>
      : <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('review.noDoubts')}</p> : <>
        <ActionStatus m={send} ok={t('correct.saved')} />
        <ul className="plain grid people">
          {l.items.map((i) => <Item key={i.track_id} visit={[i]} entities={entities} answer={(ids, a) => send.mutate({ ids, ...a })}
            kept={() => true} keep={() => {}} ticked />)}
        </ul>
      </>}</Loaded>}
  </section>;
}

export function Review() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['review'], queryFn: () => api<List<ReviewItem> & { recognising?: number; automatic?: number }>('/review'),
    refetchInterval: (query) => (query.state.data?.recognising ? 30_000 : false) });
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  return <Page title={t('nav.review')}>
    <p>{t('review.intro')}</p>
    {!!q.data?.recognising && <p className="notice">{t('review.recognising', { n: q.data.recognising })}</p>}
    <Loaded q={entities}>{(people) => <>
      {people.items.length === 0 && <p className="notice">{t('review.addFirst')} <Link to="/people">{t('nav.people')}</Link></p>}
      <Loaded q={q}>{(l) => <>
        {l.items.length === 0 && <p>{t('review.empty')}</p>}
        <Queue items={l.items} entities={people.items} automaticCount={l.automatic ?? 0} />
      </>}</Loaded>
      {people.items.length > 0 && <Doubts entities={people.items} />}
    </>}</Loaded>
  </Page>;
}
