import { useEffect, useState, type FormEvent } from 'react';
import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { useNavigate, useSearchParams } from 'react-router';
import { api, query } from '../api/client';
import type { Camera, Clip, Coverage, Entity, List, Timeline } from '../api/types';
import { CATEGORIES, ClipRow, useCategory } from '../components/domain';
import { Card, Field, Loaded, Modal, Page } from '../components/ui';
import { useI18n } from '../i18n';
import { dayEnd, dayStart } from '../lib/format';
import { ClipDetailView } from './Clip';

export function useMedia(q: string) {
  const [match, setMatch] = useState(() => matchMedia(q).matches);
  useEffect(() => {
    const m = matchMedia(q);
    const on = () => setMatch(m.matches);
    m.addEventListener('change', on);
    return () => m.removeEventListener('change', on);
  }, [q]);
  return match;
}

function Filters({ params, onApply, onReset }: { params: URLSearchParams; onApply: (p: URLSearchParams) => void; onReset: () => void }) {
  const { t } = useI18n();
  const category = useCategory();
  const cameras = useQuery({ queryKey: ['cameras'], queryFn: () => api<List<Camera>>('/cameras') });
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const next = new URLSearchParams();
    for (const [k, v] of new FormData(e.currentTarget)) if (v) next.set(k, String(v));
    onApply(next);
  }
  return <form className="filters" onSubmit={submit} key={`${params}|${cameras.data ? 1 : 0}${entities.data ? 1 : 0}`}>
    <Field label={t('common.from')}><input type="date" name="from" defaultValue={params.get('from') ?? ''} /></Field>
    <Field label={t('common.to')}><input type="date" name="to" defaultValue={params.get('to') ?? ''} /></Field>
    <Field label={t('timeline.camera')}><select name="camera" defaultValue={params.get('camera') ?? ''}>
      <option value="">{t('common.all')}</option>
      {cameras.data?.items.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
    </select></Field>
    <Field label={t('timeline.category')}><select name="category" defaultValue={params.get('category') ?? ''}>
      <option value="">{t('common.all')}</option>
      {CATEGORIES.map((c) => <option key={c} value={c}>{category(c)}</option>)}
    </select></Field>
    <Field label={t('timeline.who')}><select name="entity" defaultValue={params.get('entity') ?? ''}>
      <option value="">{t('common.all')}</option>
      {entities.data?.items.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
    </select></Field>
    <div className="row">
      <button type="submit" className="primary">{t('timeline.apply')}</button>
      <button type="button" onClick={onReset}>{t('timeline.reset')}</button>
    </div>
  </form>;
}

function CoverageList({ items }: { items: Coverage[] }) {
  const { t, dateTime } = useI18n();
  return <Card title={t('timeline.coverage')}>
    {items.length === 0 ? <p>{t('timeline.coverageNone')}</p> : <ul className="coverage-list">
      {items.map((c, i) => <li key={i} className={`cov cov-${c.kind}`}>
        <strong>{t(`coverage.${c.kind}`)}</strong> · {c.camera_name} · {dateTime(c.from)} – {dateTime(c.to)}
        {c.detail && <span className="muted"> · {c.detail}</span>}
      </li>)}
    </ul>}
  </Card>;
}

/** Visual overview only; the feed and the coverage list carry the same information accessibly. */
function Lanes({ clips, coverage, selected, onSelect }: { clips: Clip[]; coverage: Coverage[]; selected: string | null; onSelect: (id: string) => void }) {
  const { t, dateTime } = useI18n();
  const timed = clips.filter((c) => c.start);
  if (timed.length === 0) return null;
  const starts = timed.map((c) => Date.parse(c.start!));
  const min = Math.min(...starts);
  const max = Math.max(...timed.map((c) => Date.parse(c.start!) + (c.duration_ms ?? 0)));
  const span = Math.max(max - min, 60_000);
  const x = (ms: number) => Math.min(100, Math.max(0, ((ms - min) / span) * 100));
  const lanes = new Map<string, string>();
  for (const c of timed) lanes.set(c.camera_id, c.camera_name);
  for (const c of coverage) lanes.set(c.camera_id, c.camera_name);
  return <Card title={t('timeline.lanes')}>
    <p className="muted">{dateTime(new Date(min).toISOString())} – {dateTime(new Date(min + span).toISOString())}</p>
    <ul className="lanes">
      {[...lanes].map(([id, name]) => <li key={id}>
        <span>{name}</span>
        <span className="lane">
          {coverage.filter((c) => c.camera_id === id && c.kind !== 'enumerated').map((c, i) => {
            const a = x(Date.parse(c.from)), b = x(Date.parse(c.to));
            return b > a ? <span key={i} className={`band cov-${c.kind}`} title={t(`coverage.${c.kind}`)} style={{ left: `${a}%`, width: `${b - a}%` }} /> : null;
          })}
          {timed.filter((c) => c.camera_id === id).map((c) => <button key={c.asset_id} type="button" className="blip"
            style={{ left: `calc(${x(Date.parse(c.start!))}% - ${(x(Date.parse(c.start!)) * 0.0075).toFixed(3)}rem)` }} aria-pressed={selected === c.asset_id}
            aria-label={`${name}, ${dateTime(c.start)}`} onClick={() => onSelect(c.asset_id)} />)}
        </span>
      </li>)}
    </ul>
  </Card>;
}

export function TimelinePage() {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const desktop = useMedia('(min-width: 64rem)');
  const [sheet, setSheet] = useState(false);
  const selected = params.get('clip');
  const filter = new URLSearchParams(params);
  filter.delete('clip');
  const get = (k: string) => filter.get(k) ?? '';
  const q = useInfiniteQuery({
    queryKey: ['timeline', filter.toString()],
    queryFn: ({ pageParam }) => api<Timeline>(`/timeline${query({
      from: dayStart(get('from')), to: dayEnd(get('to')), camera: get('camera'), category: get('category'),
      entity: get('entity'), cursor: pageParam, limit: 50,
    })}`),
    initialPageParam: '',
    getNextPageParam: (p) => p.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
  const clips = q.data?.pages.flatMap((p) => p.items) ?? [];
  const coverage = q.data?.pages.flatMap((p) => p.coverage) ?? [];

  const select = (id: string) => {
    if (!desktop) { navigate(`/clips/${id}`); return; }
    const next = new URLSearchParams(params);
    next.set('clip', id);
    setParams(next);
  };
  const filters = <Filters params={filter} onApply={(p) => { setParams(p); setSheet(false); }} onReset={() => { setParams({}); setSheet(false); }} />;

  return <Page title={t('nav.timeline')} actions={!desktop && <button type="button" onClick={() => setSheet(true)}>{t('timeline.filters')}</button>}>
    {desktop ? filters : sheet && <Modal sheet title={t('timeline.filters')} onClose={() => setSheet(false)}>{filters}</Modal>}
    {q.data === undefined
      ? <Loaded q={q as never}>{() => null}</Loaded>
      : <div className={desktop ? 'split' : ''}>
        <div>
          {desktop && <Lanes clips={clips} coverage={coverage} selected={selected} onSelect={select} />}
          <CoverageList items={coverage} />
          <Card title={t('timeline.feed')}>
            {clips.length === 0 ? <p>{t('timeline.empty')}</p> : <ul className="plain">
              {clips.map((c) => <li key={c.asset_id}>
                <ClipRow clip={c} onSelect={desktop ? () => select(c.asset_id) : undefined} current={selected === c.asset_id} />
              </li>)}
            </ul>}
            {q.hasNextPage && <button type="button" disabled={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>{t('common.loadMore')}</button>}
          </Card>
        </div>
        {desktop && <div className="detail-pane">
          {selected ? <ClipDetailView key={selected} id={selected} /> : <p className="notice">{t('timeline.pick')}</p>}
        </div>}
      </div>}
  </Page>;
}
