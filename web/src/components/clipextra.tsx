import { useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { ClipDetail, List, Revision } from '../api/types';
import { useI18n, type Key } from '../i18n';
import { percent } from '../lib/format';
import { useCategory } from './domain';
import { Card, Field, Loaded } from './ui';

type At = (ms: number) => ReactNode;
const SOUNDS = ['dog_bark', 'cat_meow', 'doorbell', 'knock', 'glass_break', 'alarm', 'baby_cry', 'vehicle', 'door', 'footsteps', 'water'];

/** Actions a model claims to see. Never presented as observations. */
export function Actions({ clip, at }: { clip: ClipDetail; at: At }) {
  const { t, lang } = useI18n();
  const category = useCategory();
  // Each language's description repeats the same claims; show one set.
  const source = clip.descriptions.find((d) => d.language === lang && d.actions?.length) ?? clip.descriptions.find((d) => d.actions?.length);
  if (!source?.actions?.length) return null;
  return <Card title={t('clip.claimed')}>
    <p className="muted">{t('clip.claimed.help', { model: source.model })}</p>
    <ul className="plain">{source.actions.map((a, i) => <li key={i} className="item">
      {at(a.start_ms)} <span className="origin origin-inferred">{t('origin.inferred')}</span>{' '}
      {category(a.actor_category)}: <span lang="en">{a.action}</span>
      {a.uncertain && <span className="chip certainty-possible">{t('clip.uncertain')}</span>}
    </li>)}</ul>
  </Card>;
}

export function Interactions({ clip, at }: { clip: ClipDetail; at: At }) {
  const { t } = useI18n();
  const category = useCategory();
  if (!clip.interactions?.length) return null;
  const name = (id: string) => {
    const track = clip.tracks.find((x) => x.id === id);
    return track ? category(track.category) : t('common.unknown');
  };
  return <Card title={t('clip.interactions')}>
    <p className="muted">{t('clip.interactions.help')}</p>
    <ul className="plain">{clip.interactions.map((x, i) => <li key={i} className="item">
      {at(x.start_ms)} <span className="origin origin-inferred">{t('origin.inferred')}</span>{' '}
      {x.kind === 'carrying' || x.kind === 'near'
        ? t(`interaction.${x.kind}`, { subject: name(x.subject_track_id), object: name(x.object_track_id) })
        : `${name(x.subject_track_id)} – ${x.kind} – ${name(x.object_track_id)}`}
      <span className="muted"> · {t('common.confidence', { pct: percent(x.confidence) })}</span>
    </li>)}</ul>
  </Card>;
}

export function Sounds({ clip, at }: { clip: ClipDetail; at: At }) {
  const { t } = useI18n();
  if (!clip.sounds?.length) return null;
  return <Card title={t('clip.sounds')}>
    <ul className="plain">{clip.sounds.map((s, i) => <li key={i} className="item">
      {at(s.start_ms)} {SOUNDS.includes(s.label) ? t(`sound.${s.label}` as Key) : s.label}
      <span className="muted"> · {t('common.confidence', { pct: percent(s.confidence) })}</span>
    </li>)}</ul>
  </Card>;
}

function Run({ run, heading }: { run: Revision; heading: string }) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const found = Object.entries(run.categories ?? {});
  const status = ['current', 'superseded', 'invalidated'].includes(run.status) ? t(`revision.status.${run.status}` as Key) : run.status;
  return <section aria-label={heading}>
    <h3>{heading}</h3>
    <p className="muted">{dateTime(run.finished_at)} · {run.processor}@{run.version} · {run.model_rev || '—'} · {status}</p>
    <dl className="facts">
      <dt>{t('revision.categories')}</dt>
      <dd>{found.length ? found.map(([c, n]) => `${category(c)}: ${n}`).join(', ') : t('revision.nothing')}</dd>
      <dt>{t('revision.transcript')}</dt><dd>{run.transcript || t('revision.nothing')}</dd>
      <dt>{t('revision.description')}</dt><dd>{run.description || t('revision.nothing')}</dd>
    </dl>
  </section>;
}

function Compare({ runs }: { runs: Revision[] }) {
  const { t, dateTime } = useI18n();
  const processors = [...new Set(runs.map((r) => r.processor))];
  // Start where there is something to compare.
  const [processor, setProcessor] = useState(processors.find((p) => runs.filter((r) => r.processor === p).length > 1) ?? processors[0]);
  const [picked, setPicked] = useState<{ a?: string; b?: string }>({});
  const mine = runs.filter((r) => r.processor === processor);
  const newer = mine.find((r) => r.run_id === picked.b) ?? mine.find((r) => r.status === 'current') ?? mine[0];
  const older = mine.find((r) => r.run_id === picked.a) ?? mine.find((r) => r.run_id !== newer?.run_id);
  const label = (r: Revision) => `${dateTime(r.finished_at)} · ${r.version} · ${r.model_rev || '—'}`;
  const select = (side: 'a' | 'b', value: Revision, text: string) => <Field label={text}>
    <select value={value.run_id} onChange={(e) => setPicked({ a: older?.run_id, b: newer.run_id, [side]: e.target.value })}>
      {mine.map((r) => <option key={r.run_id} value={r.run_id}>{label(r)}</option>)}
    </select>
  </Field>;
  const same = older && JSON.stringify([older.categories, older.transcript, older.description]) === JSON.stringify([newer.categories, newer.transcript, newer.description]);
  return <>
    <div className="row">
      <Field label={t('system.col.processor')}>
        <select value={processor} onChange={(e) => { setProcessor(e.target.value); setPicked({}); }}>
          {processors.map((p) => <option key={p} value={p}>{p}</option>)}
        </select>
      </Field>
      {older && <>{select('a', older, t('revision.earlier'))}{select('b', newer, t('revision.later'))}</>}
    </div>
    {older
      ? <>
        <p role="status">{t(same ? 'revision.same' : 'revision.differs')}</p>
        <div className="compare"><Run run={older} heading={t('revision.earlier')} /><Run run={newer} heading={t('revision.later')} /></div>
      </>
      : <>
        <p>{t('revision.single')}</p>
        <div className="compare"><Run run={newer} heading={t('revision.later')} /></div>
      </>}
  </>;
}

export function Revisions({ assetId }: { assetId: string }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ['revisions', assetId], queryFn: () => api<List<Revision>>(`/assets/${assetId}/revisions`), enabled: open });
  return <Card>
    <details onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>{t('revision.title')}</summary>
      {open && <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('clip.noProvenance')}</p> : <Compare runs={l.items} />}</Loaded>}
    </details>
  </Card>;
}
