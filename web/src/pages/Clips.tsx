import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Link, useSearchParams } from 'react-router';
import { api, query } from '../api/client';
import type { Camera, Clip, Entity, List, Overview, Timeline } from '../api/types';
import { Identity, useCategory } from '../components/domain';
import { Field, Loaded, Page } from '../components/ui';
import { useI18n } from '../i18n';
import { offset } from '../lib/format';

/** Everything recorded, newest first: the timeline shows only the past week. */
const SINCE = '2000-01-01T00:00:00Z';

function Status() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['overview'], queryFn: () => api<Overview>('/overview'), refetchInterval: 15_000 });
  const o = q.data;
  if (!o) return null;
  return <p role="status" className="notice">
    {t('clips.status', { clips: o.clips, analysed: o.analysed, recognised: o.recognised })}
    {o.pending > 0 && ` ${t('clips.working', { n: o.pending })}`}
    {o.failed > 0 && <> <Link to="/check">{t('clips.failed', { n: o.failed })}</Link></>}
  </p>;
}

function Tile({ clip }: { clip: Clip }) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const named = clip.identities.filter((i) => i.name && i.certainty !== 'unknown');
  return <Link className="tile" to={`/clips/${clip.asset_id}`}>
    {clip.thumbnail_url
      ? <img src={clip.thumbnail_url} alt="" width="320" height="180" loading="lazy" />
      : <span className="thumb-missing" aria-hidden="true" />}
    <span className="tile-text">
      <strong>{dateTime(clip.start)}</strong>
      <span className="muted">{clip.camera_name}{clip.duration_ms != null ? ` · ${offset(clip.duration_ms)}` : ''}</span>
      <span className="chips">
        {named.map((i, n) => <Identity key={n} id={i} />)}
        {clip.categories.map((c) => <span key={c} className="chip">{category(c)}</span>)}
        {clip.analysis !== 'done' && <span className="chip muted">{t(`analysis.${clip.analysis}`)}</span>}
      </span>
    </span>
  </Link>;
}

export function ClipsPage() {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const camera = params.get('camera') ?? '', entity = params.get('entity') ?? '';
  const cameras = useQuery({ queryKey: ['cameras'], queryFn: () => api<List<Camera>>('/cameras') });
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  const q = useInfiniteQuery({
    queryKey: ['timeline', 'clips', camera, entity],
    queryFn: ({ pageParam }) => api<Timeline>(`/timeline${query({ from: SINCE, camera, entity, cursor: pageParam, limit: 48 })}`),
    initialPageParam: '',
    getNextPageParam: (p) => p.next_cursor ?? undefined,
    refetchInterval: 30_000,
  });
  const clips = q.data?.pages.flatMap((p) => p.items) ?? [];
  const set = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value); else next.delete(key);
    setParams(next, { replace: true });
  };
  return <Page title={t('nav.clips')}>
    <Status />
    <div className="row end">
      <Field label={t('timeline.camera')}><select value={camera} onChange={(e) => set('camera', e.target.value)}>
        <option value="">{t('common.all')}</option>
        {cameras.data?.items.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
      </select></Field>
      <Field label={t('timeline.who')}><select value={entity} onChange={(e) => set('entity', e.target.value)}>
        <option value="">{t('common.all')}</option>
        {entities.data?.items.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
      </select></Field>
    </div>
    {q.data === undefined
      ? <Loaded q={q as never}>{() => null}</Loaded>
      : clips.length === 0 ? <p>{t('clips.empty')} <Link to="/setup">{t('nav.setup')}</Link></p>
        : <ul className="tiles">{clips.map((c) => <li key={c.asset_id}><Tile clip={c} /></li>)}</ul>}
    {q.hasNextPage && <button type="button" disabled={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>{t('common.loadMore')}</button>}
  </Page>;
}
