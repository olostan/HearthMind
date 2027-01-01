import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Box, Clip, ClipDetail, CoverageSummary, Evidence, IdentityRef, Statement, Track } from '../api/types';
import { useI18n, type Key } from '../i18n';
import { boxAt, fading, offset, percent } from '../lib/format';
import { Loaded, Modal } from './ui';
import { single } from '../lib/zoom';

export const CATEGORIES = ['person', 'cat', 'dog', 'bird', 'car', 'truck', 'bicycle', 'motorcycle', 'package', 'object'] as const;

export function useCategory() {
  const { t } = useI18n();
  return (c: string) => ((CATEGORIES as readonly string[]).includes(c) ? t(`cat.${c}` as Key) : c);
}

/** Never shows a name without saying how certain it is. */
export function Identity({ id }: { id: IdentityRef }) {
  const { t } = useI18n();
  const known = id.certainty !== 'unknown' && id.name;
  return <span className={`chip certainty-${id.certainty}`}>
    {known ? `${id.name} · ${t(`certainty.${id.certainty}`)}` : t('certainty.unknown')}
    {known && id.certainty !== 'confirmed' ? ` ${percent(id.confidence)}` : ''}
  </span>;
}

export function ClipRow({ clip, to, onSelect, current }: { clip: Clip; to?: string; onSelect?: () => void; current?: boolean }) {
  const { t, dateTime } = useI18n();
  const category = useCategory();
  const body = <>
    {clip.thumbnail_url
      ? <img src={clip.thumbnail_url} alt="" width="128" height="72" loading="lazy" />
      : <span className="thumb-missing" aria-hidden="true" />}
    <span className="clip-text">
      <strong>{clip.camera_name}</strong>
      <span>{dateTime(clip.start)}{clip.duration_ms != null ? ` · ${offset(clip.duration_ms)}` : ''}</span>
      <span className="chips">
        {clip.categories.map((c) => <span key={c} className="chip">{category(c)}</span>)}
        {clip.identities.map((i, n) => <Identity key={n} id={i} />)}
        {clip.pinned && <span className="chip">{t('clip.pinned')}</span>}
        {clip.analysis !== 'done' && <span className="chip muted">{t(`analysis.${clip.analysis}`)}</span>}
      </span>
      {clip.description && <span className="muted">{t('origin.inferred')}: {clip.description}</span>}
    </span>
  </>;
  return onSelect
    ? <button type="button" className="clip-row" aria-current={current || undefined} onClick={onSelect}>{body}</button>
    : <Link className="clip-row" to={to ?? `/clips/${clip.asset_id}`}>{body}</Link>;
}

export interface Seek { ms: number; n: number }

const NAMES_KEY = 'hm.boxes';

/** Outlines and names over the video, in the video's own pixels. */
export function Overlay({ tracks, chosen, now, size, names }: { tracks: Track[]; chosen?: Box[] | null; now: number; size: { w: number; h: number }; names: boolean }) {
  const category = useCategory();
  const found = names ? tracks.filter((tr) => ['person', 'cat', 'dog'].includes(tr.category)).flatMap((tr) => {
    const drawn = fading(tr.boxes, now);
    const who = tr.identities[0];
    const label = !who?.name || who.certainty === 'unknown' ? category(tr.category) : who.certainty === 'possible' ? `${who.name}?` : who.name;
    return drawn ? [{ id: tr.id, ...drawn, label, who: who?.certainty === 'unknown' ? null : who?.entity_id ?? null }] : [];
  }) : [];
  // Somebody who is in plain sight needs no ghost of where they were.
  const marks = single(found.filter((m) => m.opacity === 1 || !m.who || !found.some((o) => o.who === m.who && o.opacity === 1)), now);
  const picked = chosen ? boxAt(chosen, now) : null;
  if (!marks.length && !picked) return null;
  const text = size.h * 0.045;
  return <svg className="overlay" viewBox={`0 0 ${size.w} ${size.h}`} aria-hidden="true">
    {marks.map((m) => {
      const x = m.box.x * size.w, y = m.box.y * size.h;
      // Above the box, or inside it at the top edge of the picture.
      const base = y > text * 1.3 ? y - text * 0.35 : y + text;
      return <g key={m.id} opacity={m.opacity}>
        <rect className="subject" x={x} y={y} width={m.box.w * size.w} height={m.box.h * size.h} />
        <text x={x + text * 0.2} y={base} style={{ fontSize: `calc(${text}px / var(--zoom, 1))` }}>{m.label}</text>
      </g>;
    })}
    {picked && <rect x={picked.x * size.w} y={picked.y * size.h} width={picked.w * size.w} height={picked.h * size.h} />}
  </svg>;
}

export function Player({ clip, seek, boxes }: { clip: Clip & { tracks?: Track[] }; seek: Seek; boxes?: Box[] | null }) {
  const { t } = useI18n();
  const ref = useRef<HTMLVideoElement>(null);
  const [failed, setFailed] = useState(false);
  const [now, setNow] = useState(0);
  const [size, setSize] = useState({ w: 16, h: 9 });
  const [playing, setPlaying] = useState(false);
  const [names, setNames] = useState(() => localStorage.getItem(NAMES_KEY) !== 'off');
  useEffect(() => {
    const v = ref.current;
    if (!v) return;
    const apply = () => { v.currentTime = seek.ms / 1000; setNow(seek.ms); };
    if (v.readyState >= 1) apply();
    else v.addEventListener('loadedmetadata', apply, { once: true });
    return () => v.removeEventListener('loadedmetadata', apply);
  }, [seek, clip.media_url]);
  useEffect(() => setFailed(false), [clip.media_url]);
  // "timeupdate" fires a few times a second, too coarse for boxes that move.
  useEffect(() => {
    if (!playing) return;
    let frame = requestAnimationFrame(function step() {
      if (ref.current) setNow(ref.current.currentTime * 1000);
      frame = requestAnimationFrame(step);
    });
    return () => cancelAnimationFrame(frame);
  }, [playing]);
  if (!clip.media_url) return <p className="notice">{t('clip.noMedia', { state: clip.state })}</p>;
  return <div>
    <div className="player">
      <video ref={ref} src={clip.media_url} poster={clip.thumbnail_url ?? undefined} controls playsInline preload="metadata"
        onError={() => setFailed(true)} onTimeUpdate={(e) => setNow(e.currentTarget.currentTime * 1000)}
        onPlay={() => setPlaying(true)} onPause={() => setPlaying(false)} onEnded={() => setPlaying(false)}
        onLoadedMetadata={(e) => { const v = e.currentTarget; if (v.videoWidth) setSize({ w: v.videoWidth, h: v.videoHeight }); }} />
      <Overlay tracks={clip.tracks ?? []} chosen={boxes} now={now} size={size} names={names} />
    </div>
    {!!clip.tracks?.length && <label className="check"><input type="checkbox" checked={names}
      onChange={() => { localStorage.setItem(NAMES_KEY, names ? 'off' : 'on'); setNames(!names); }} /><span>{t('clip.showNames')}</span></label>}
    {failed && <p role="alert" className="notice warn">{t('clip.mediaError')}</p>}
  </div>;
}

export function EvidenceSheet({ ev, onClose }: { ev: Evidence; onClose: () => void }) {
  const { t, dateTime } = useI18n();
  const q = useQuery({ queryKey: ['asset', ev.asset_id], queryFn: () => api<ClipDetail>(`/assets/${ev.asset_id}`) });
  const [seek] = useState<Seek>({ ms: ev.start_ms, n: 0 });
  return <Modal title={t('evidence.title')} onClose={onClose} sheet>
    <p>{ev.camera_name} · {dateTime(ev.time)} · {offset(ev.start_ms)}–{offset(ev.end_ms)}</p>
    <Loaded q={q}>{(clip) => <Player clip={clip} seek={seek} />}</Loaded>
    <p><Link to={`/clips/${ev.asset_id}?t=${ev.start_ms}`} onClick={onClose}>{t('evidence.full')}</Link></p>
  </Modal>;
}

export function EvidenceLinks({ evidence }: { evidence: Evidence[] | null | undefined }) {
  const { t, dateTime } = useI18n();
  const [open, setOpen] = useState<Evidence | null>(null);
  if (!evidence?.length) return null;
  return <>
    <ul className="evidence" aria-label={t('evidence.title')}>
      {evidence.map((e, i) => <li key={i}>
        <button type="button" className="link" onClick={() => setOpen(e)}>
          ▶ {t('evidence.play', { camera: e.camera_name, time: `${dateTime(e.time)} @${offset(e.start_ms)}` })}
        </button>
      </li>)}
    </ul>
    {open && <EvidenceSheet ev={open} onClose={() => setOpen(null)} />}
  </>;
}

export function Statements({ items }: { items: Statement[] }) {
  const { t } = useI18n();
  return <ul className="statements">
    {items.map((s, i) => <li key={i}>
      <span className={`origin origin-${s.origin}`}>{t(`origin.${s.origin}`)}</span>{' '}
      <span>{s.text}</span>
      {s.confidence != null && <span className="muted"> ({t('common.confidence', { pct: percent(s.confidence) })})</span>}
      <EvidenceLinks evidence={s.evidence} />
    </li>)}
  </ul>;
}

export function CoverageNote({ c }: { c: CoverageSummary }) {
  const { t, dateTime } = useI18n();
  return <div className="coverage-note">
    <p>{t('coverage.summary', {
      from: dateTime(c.from), to: dateTime(c.to), processed: c.clips_processed, total: c.clips_total,
      cameras: c.cameras.join(', ') || t('common.none'),
    })}</p>
    {c.limitations.length > 0 && <>
      <p><strong>{t('coverage.limitations')}</strong></p>
      <ul>{c.limitations.map((l, i) => <li key={i}>{l}</li>)}</ul>
    </>}
  </div>;
}
