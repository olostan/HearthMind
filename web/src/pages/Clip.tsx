import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useParams, useSearchParams } from 'react-router';
import { api } from '../api/client';
import type { ClipDetail, Entity, List, Track } from '../api/types';
import { CATEGORIES, Identity, Player, useCategory, type Seek } from '../components/domain';
import { ActionStatus, Card, ConfirmButton, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { Actions as ClaimedActions, Interactions, Revisions, Sounds } from '../components/clipextra';
import { offset, percent } from '../lib/format';

export const AFFECTED = ['asset', 'timeline', 'review', 'episodes', 'episode', 'entity', 'entities', 'search', 'digest', 'state', 'revisions', 'coverage', 'chat-sessions'];

export interface CorrectionBody { type: 'identity' | 'category' | 'reject_identity'; track_id: string; entity_id: string | null; category?: string; expected_revision?: number }
export const useCorrection = () => useAction((body: CorrectionBody) => api('/corrections', { method: 'POST', body }), AFFECTED);

export function TrackCorrection({ track }: { track: Track }) {
  const { t } = useI18n();
  const category = useCategory();
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  const correct = useCorrection();
  const base = { track_id: track.id, expected_revision: track.revision };
  const named = track.identities.find((i) => i.entity_id && i.certainty !== 'unknown');
  return <details>
    <summary>{t('correct.title')}</summary>
    <form className="row end" onSubmit={(e: FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const v = String(new FormData(e.currentTarget).get('entity'));
      correct.mutate({ ...base, type: 'identity', entity_id: v || null });
    }}>
      <Field label={t('correct.who')}><select name="entity">
        <option value="">{t('correct.unknown')}</option>
        {entities.data?.items.map((e) => <option key={e.id} value={e.id}>{e.name}</option>)}
      </select></Field>
      <button type="submit">{t('correct.apply')}</button>
    </form>
    {named && <button type="button" onClick={() => correct.mutate({ ...base, type: 'reject_identity', entity_id: named.entity_id })}>
      {t('correct.reject', { name: named.name ?? '' })}
    </button>}
    <form className="row end" onSubmit={(e) => {
      e.preventDefault();
      correct.mutate({ ...base, type: 'category', entity_id: null, category: String(new FormData(e.currentTarget).get('category')) });
    }}>
      <Field label={t('correct.category')}><select name="category" defaultValue={track.category}>
        {CATEGORIES.map((c) => <option key={c} value={c}>{category(c)}</option>)}
      </select></Field>
      <button type="submit">{t('correct.saveCategory')}</button>
    </form>
    <ActionStatus m={correct} ok={t('correct.saved')} />
  </details>;
}

function Actions({ clip }: { clip: ClipDetail }) {
  const { t } = useI18n();
  const { admin } = useSession();
  const act = useAction((v: { verb: string; body?: unknown }) => api(`/assets/${clip.asset_id}/${v.verb}`, { method: 'POST', body: v.body }), AFFECTED);
  return <div>
    <div className="row" role="group" aria-label={t('clip.actions')}>
      <button type="button" onClick={() => act.mutate({ verb: 'pin', body: { pinned: !clip.pinned } })}>{clip.pinned ? t('clip.unpin') : t('clip.pin')}</button>
      {admin && <>
        <ConfirmButton label={t('clip.reprocess')} message={t('clip.reprocess.confirm')} onConfirm={() => act.mutate({ verb: 'reprocess', body: { processors: ['perceive'] } })} />
        <ConfirmButton danger label={t('clip.evict')} message={t('clip.evict.confirm')} onConfirm={() => act.mutate({ verb: 'evict' })} />
        <ConfirmButton danger label={t('clip.erase')} message={t('clip.erase.confirm')} onConfirm={() => act.mutate({ verb: 'erase' })} />
      </>}
    </div>
    <ActionStatus m={act} ok={t('common.accepted')} />
  </div>;
}

function Detail({ clip, startMs }: { clip: ClipDetail; startMs: number }) {
  const { t, lang, dateTime } = useI18n();
  const category = useCategory();
  const [seek, setSeek] = useState<Seek>({ ms: startMs, n: 0 });
  const [shown, setShown] = useState<string | null>(null);
  const play = (ms: number) => setSeek((s) => ({ ms, n: s.n + 1 }));
  const at = (ms: number) => <button type="button" className="link" onClick={() => play(ms)} aria-label={t('clip.seek', { time: offset(ms) })}>▶ {offset(ms)}</button>;
  // One language at a time: the one the page is in, else English.
  const mine = clip.descriptions.filter((d) => d.language === lang);
  const described = mine.length ? mine : clip.descriptions.filter((d) => d.language === 'en');
  return <>
    <Card>
      <h2>{clip.camera_name} · {dateTime(clip.start)}</h2>
      <p className="muted">{t('clip.timeBasis', { basis: clip.time_basis })} · {t(`analysis.${clip.analysis}`)}</p>
      <Player clip={clip} seek={seek} boxes={clip.tracks.find((x) => x.id === shown)?.boxes} />
      {clip.episode_id && <p><Link to={`/episodes/${clip.episode_id}`}>{t('clip.episode')}</Link></p>}
      <Actions clip={clip} />
    </Card>
    <Card title={t('clip.description')}>
      {described.length === 0 ? <p>{t('clip.noDescription')}</p> : described.map((d) => <div key={d.id} lang={d.language}>
        <p>{d.text}</p>
        <p className="muted">{t('clip.descriptionInferred', { model: d.model })}</p>
      </div>)}
    </Card>
    <ClaimedActions clip={clip} at={at} />
    <Card title={t('clip.tracks')}>
      {clip.tracks.length === 0 ? <p>{t('clip.noTracks')}</p> : <ul className="plain">
        {clip.tracks.map((tr) => <li key={tr.id} className="item">
          <div className="row">
            <strong>{category(tr.category)}</strong>
            {at(tr.start_ms)}<span>– {offset(tr.end_ms)}</span>
            <span className="muted">{t('common.confidence', { pct: percent(tr.confidence) })}</span>
            {tr.identities.map((i, n) => <Identity key={n} id={i} />)}
            {tr.boxes.length > 0 && <button type="button" aria-pressed={shown === tr.id}
              onClick={() => { setShown(shown === tr.id ? null : tr.id); play(tr.start_ms); }}>
              {shown === tr.id ? t('clip.hideBoxes') : t('clip.showBoxes')}
            </button>}
          </div>
          <TrackCorrection track={tr} />
        </li>)}
      </ul>}
    </Card>
    <Interactions clip={clip} at={at} />
    <Sounds clip={clip} at={at} />
    <Card title={t('clip.transcript')}>
      {clip.transcripts.some((s) => s.speaker) && <p className="muted">{t('clip.speaker.help')}</p>}
      {clip.transcripts.length === 0 ? <p>{t('clip.noTranscript')}</p> : <ul className="plain">
        {clip.transcripts.map((s, i) => <li key={i}>
          {at(s.start_ms)} {s.speaker && <span className="chip">{t('clip.speaker', { label: s.speaker })}</span>} <span lang={s.language ?? undefined}>{s.text}</span>
        </li>)}
      </ul>}
    </Card>
    <Revisions assetId={clip.asset_id} />
    <Card>
      <details>
        <summary>{t('clip.provenance')}</summary>
        {clip.provenance.length === 0 ? <p>{t('clip.noProvenance')}</p> : <ul>
          {clip.provenance.map((p, i) => <li key={i}>
            {p.processor}@{p.version} · {p.model_rev || '—'} · {p.status} · {p.finished_at ? dateTime(p.finished_at) : '—'}
          </li>)}
        </ul>}
      </details>
    </Card>
  </>;
}

export function ClipDetailView({ id, startMs = 0 }: { id: string; startMs?: number }) {
  const q = useQuery({ queryKey: ['asset', id], queryFn: () => api<ClipDetail>(`/assets/${id}`) });
  return <Loaded q={q}>{(clip) => <Detail clip={clip} startMs={startMs} />}</Loaded>;
}

export function ClipPage() {
  const { id = '' } = useParams();
  const [params] = useSearchParams();
  const { t } = useI18n();
  const ms = Number(params.get('t'));
  return <Page title={t('clip.title')}>
    <ClipDetailView key={`${id}:${ms}`} id={id} startMs={Number.isFinite(ms) && ms > 0 ? ms : 0} />
  </Page>;
}
