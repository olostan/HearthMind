import { useState } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Link, useNavigate, useParams } from 'react-router';
import { api, query } from '../api/client';
import type { Episode, List } from '../api/types';
import { ClipRow, Identity, useCategory } from '../components/domain';
import { ActionStatus, Card, ConfirmButton, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { dayEnd, dayStart, percent } from '../lib/format';

const AFFECTED = ['episodes', 'episode', 'timeline', 'asset', 'digest'];

function Summary({ e }: { e: Episode }) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  return <div>
    <p><strong>{dateTime(e.start)} – {dateTime(e.end)}</strong></p>
    <p>{e.cameras.join(' → ')}</p>
    <p className="chips">
      {e.categories.map((c) => <span className="chip" key={c}>{category(c)}</span>)}
      {e.entities.map((i, n) => <Identity key={n} id={i} />)}
    </p>
    <p className="muted">{t('origin.inferred')} · {t('common.confidence', { pct: percent(e.confidence) })} · {t('episodes.revision', { n: e.revision })}</p>
    {e.note && <p>{t('episodes.note')}: {e.note}</p>}
  </div>;
}

export function Episodes() {
  const { t, dateTime } = useI18n();
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  const [picked, setPicked] = useState<string[]>([]);
  const q = useInfiniteQuery({
    queryKey: ['episodes', from, to],
    queryFn: ({ pageParam }) => api<List<Episode>>(`/episodes${query({ from: dayStart(from), to: dayEnd(to), cursor: pageParam })}`),
    initialPageParam: '',
    getNextPageParam: (p) => p.next_cursor ?? undefined,
  });
  const merge = useAction(() => api('/episodes/merge', { method: 'POST', body: { episode_ids: picked } }).then(() => setPicked([])), AFFECTED);
  const items = q.data?.pages.flatMap((p) => p.items) ?? [];
  return <Page title={t('nav.episodes')}>
    <div className="row end">
      <Field label={t('common.from')}><input type="date" value={from} onChange={(e) => setFrom(e.target.value)} /></Field>
      <Field label={t('common.to')}><input type="date" value={to} onChange={(e) => setTo(e.target.value)} /></Field>
      <ConfirmButton label={t('episodes.merge')} message={t('episodes.merge.confirm')} disabled={picked.length < 2} onConfirm={() => merge.mutate()} />
    </div>
    <ActionStatus m={merge} />
    {q.data === undefined ? <Loaded q={q as never}>{() => null}</Loaded> : items.length === 0 ? <p>{t('episodes.empty')}</p> : <ul className="plain grid">
      {items.map((e) => <li key={e.id} className="card">
        <label className="check">
          <input type="checkbox" checked={picked.includes(e.id)}
            onChange={(ev) => setPicked(ev.target.checked ? [...picked, e.id] : picked.filter((x) => x !== e.id))} />
          <span>{t('episodes.select', { when: dateTime(e.start) })}</span>
        </label>
        <Summary e={e} />
        <Link to={`/episodes/${e.id}`}>{t('episodes.open')}</Link>
      </li>)}
    </ul>}
    {q.hasNextPage && <button type="button" onClick={() => q.fetchNextPage()}>{t('common.loadMore')}</button>}
  </Page>;
}

export function EpisodePage() {
  const { id = '' } = useParams();
  const { t } = useI18n();
  const navigate = useNavigate();
  const q = useQuery({ queryKey: ['episode', id], queryFn: () => api<Episode>(`/episodes/${id}`) });
  const split = useAction((asset_id: string) => api(`/episodes/${id}/split`, { method: 'POST', body: { asset_id } }).then(() => navigate('/episodes')), AFFECTED);
  return <Page title={t('nav.episodes')}>
    <Loaded q={q}>{(e) => {
      const clips = [...e.clips].sort((a, b) => (a.start ?? '').localeCompare(b.start ?? ''));
      return <Card>
        <Summary e={e} />
        <ul className="plain">{clips.map((c, i) => <li key={c.asset_id} className="item">
          <ClipRow clip={c} />
          {i > 0 && <ConfirmButton label={t('episodes.split')} message={t('episodes.split.confirm')} onConfirm={() => split.mutate(c.asset_id)} />}
        </li>)}</ul>
        <ActionStatus m={split} />
      </Card>;
    }}</Loaded>
  </Page>;
}
