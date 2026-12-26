import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { Link, useSearchParams } from 'react-router';
import { api, query } from '../api/client';
import type { ClipDetail, Day, DayClip, Entity, List, Overview } from '../api/types';
import { Overlay, useCategory } from '../components/domain';
import { Icon } from '../components/icons';
import { MAX_SPAN, Strip, SUBJECTS } from '../components/strip';
import { Loaded, Page } from '../components/ui';
import { useZoom } from '../components/zoom';
import { useI18n } from '../i18n';
import { at, segments, step } from '../lib/day';

function Status() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['overview'], queryFn: () => api<Overview>('/overview'), refetchInterval: 15_000 });
  const o = q.data;
  if (!o) return null;
  return <p role="status" className="muted">
    {t('clips.status', { clips: o.clips, analysed: o.analysed, recognised: o.recognised })}
    {o.pending > 0 && ` ${t('clips.working', { n: o.pending })}`}
    {o.failed > 0 && <> <Link to="/check">{t('clips.failed', { n: o.failed })}</Link></>}
  </p>;
}

const ZOOMS = [['day.zoomDay', MAX_SPAN], ['day.zoom3h', 10_800_000], ['day.zoom1h', 3_600_000], ['day.zoom10m', 600_000], ['day.zoom2m', 120_000]] as const;

/** The moment on screen, as the address keeps it: a camera and a whole second. */
interface Moment { at: number | null; camera: string }

// Off while we find out whether the second player makes clips restart mid-way.
const PRELOAD: boolean = false;

function Viewer({ day, entities, who, setWho, start: linked, remember }: {
  day: Day; entities: Entity[]; who: string; setWho: (id: string) => void; start: Moment; remember: (date: string, at: number, camera: string) => void;
}) {
  const { t, lang } = useI18n();
  const category = useCategory();
  const list = useMemo(() => segments(day.clips, who), [day, who]);
  const inDay = linked.at !== null && linked.at >= day.from && linked.at < day.to ? linked.at : null;
  const [time, setTime] = useState(() => inDay ?? segments(day.clips, who).at(-1)?.from ?? day.from + 43_200_000);
  const [span, setSpan] = useState(3_600_000);
  const [camera, setCamera] = useState(inDay === null ? '' : linked.camera);
  const [playing, setPlaying] = useState(false);
  const [full, setFull] = useState(false);
  const [names, setNames] = useState(() => localStorage.getItem('hm.boxes') !== 'off');
  const [position, setPosition] = useState(0);
  const [size, setSize] = useState({ w: 16, h: 9 });
  const root = useRef<HTMLDivElement>(null);

  const current = at(list, time, camera);
  const clip = current?.clip;
  const others = [...new Set(day.clips.filter((c) => c !== clip && c.at <= time && time < c.at + c.duration_ms).map((c) => c.camera_id))];
  const nameOf = useCallback((id: string) => day.cameras.find((c) => c.id === id)?.name ?? '', [day]);
  const colour = useCallback((entity: string | null) => {
    const i = entities.findIndex((e) => e.id === entity);
    return i < 0 ? '#8a96a8' : SUBJECTS[i % SUBJECTS.length]!;
  }, [entities]);
  const clock = useCallback((ms: number, seconds: boolean) => new Intl.DateTimeFormat(lang === 'uk' ? 'uk-UA' : 'en-GB',
    { hour: '2-digit', minute: '2-digit', second: seconds ? '2-digit' : undefined, hourCycle: 'h23' }).format(ms), [lang]);

  const detail = useQuery({ queryKey: ['asset', clip?.asset_id], queryFn: () => api<ClipDetail>(`/assets/${clip!.asset_id}`), enabled: Boolean(clip), placeholderData: keepPreviousData });
  const tracks = detail.data && detail.data.asset_id === clip?.asset_id ? detail.data.tracks ?? [] : [];

  // The address follows what is on screen, a second at a time, once it settles.
  const second = Math.floor(time / 1000), shownCamera = clip?.camera_id ?? camera;
  useEffect(() => {
    const later = setTimeout(() => remember(day.date, second, shownCamera), 400);
    return () => clearTimeout(later);
  }, [remember, day.date, second, shownCamera]);
  const [copied, setCopied] = useState(false);
  const share = () => {
    remember(day.date, second, shownCamera);
    const link = new URL(window.location.href);
    link.search = new URLSearchParams({ date: day.date, t: String(second), ...(shownCamera && { camera: shownCamera }), ...(who && { entity: who }) }).toString();
    // The share sheet on a phone; elsewhere the clipboard.
    if (navigator.share) void navigator.share({ url: link.href }).catch(() => {});
    else void navigator.clipboard?.writeText(link.href).then(() => { setCopied(true); setTimeout(() => setCopied(false), 2000); });
  };

  // In full screen the controls float over the picture and get out of the way.
  const [awake, setAwake] = useState(true);
  const [touched, setTouched] = useState(0);
  useEffect(() => {
    if (!full || !playing || !awake) return;
    const later = setTimeout(() => setAwake(false), 3000);
    return () => clearTimeout(later);
  }, [full, playing, awake, touched]);
  const hidden = full && !awake;

  // Only a refusal stops playback; changing the source also rejects the promise.
  const start = useCallback((v: HTMLVideoElement) => {
    void v.play()?.catch((e: Error) => { if (e.name === 'NotAllowedError') setPlaying(false); });
  }, []);

  // Following somebody who is not on screen goes to their next time, or their last.
  useEffect(() => {
    if (!who || at(list, time, camera)) return;
    const target = list.find((s) => s.from >= time) ?? list.at(-1);
    if (target) { setCamera(target.clip.camera_id); setTime(target.from + 1); }
    // Only when the choice of person changes, not as the playhead moves.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [who, list]);

  // Moving by hand: the clip under the playhead shows that very frame. Playback
  // waits while a finger is on the timeline, and left where nothing was recorded
  // it stops there instead of skipping ahead.
  const [held, setHeld] = useState(false);
  const holding = useRef(false), aimed = useRef(time);
  const settle = useCallback(() => { if (!at(list, aimed.current, '')) setPlaying(false); }, [list]);
  const hold = useCallback((down: boolean) => {
    if (down) aimed.current = time;
    holding.current = down;
    setHeld(down);
    if (!down) settle();
  }, [time, settle]);
  const go = useCallback((next: number, on?: string) => {
    const bounded = Math.min(day.to - 1, Math.max(day.from, next));
    aimed.current = bounded;
    if (!holding.current) settle();
    if (on !== undefined) setCamera(on);
    setTime(bounded);
  }, [day, settle]);
  const offset = clip ? Math.max(0, time - clip.at) / 1000 : 0;

  // What playback will most likely show next. Two video elements take turns:
  // while one plays, the other loads this and waits at the right moment.
  const stop = current?.to;
  const after = stop === undefined ? list.find((s) => s.from > time)
    : list.find((s) => s.clip !== clip && s.from <= stop && s.to > stop + 500) ?? list.find((s) => s.clip !== clip && s.from >= stop - 250);
  const upcoming = after?.clip;
  const waitAt = after ? Math.max(0, Math.max(after.from, stop ?? after.from) - after.clip.at) / 1000 : 0;
  useQuery({ queryKey: ['asset', upcoming?.asset_id], queryFn: () => api<ClipDetail>(`/assets/${upcoming!.asset_id}`), enabled: Boolean(upcoming) });
  const elements = useRef<(HTMLVideoElement | null)[]>([null, null]);
  const slots = useRef<{ on: 0 | 1; held: (DayClip | undefined)[] }>({ on: 0, held: [undefined, undefined] });
  const slot = slots.current;
  const other = (): 0 | 1 => (slot.on === 0 ? 1 : 0);
  if (clip && slot.held[slot.on]?.asset_id !== clip.asset_id) {
    if (slot.held[other()]?.asset_id === clip.asset_id) slot.on = other();
    else slot.held[slot.on] = clip;
  }
  if (PRELOAD && upcoming && upcoming.asset_id !== clip?.asset_id) slot.held[other()] = upcoming;
  const on = slot.on;
  const video = () => elements.current[on];
  // A phone lets an element play later only if it was touched by a tap.
  const toggle = () => { if (!playing) elements.current[other()]?.load(); setPlaying(!playing); };
  useEffect(() => {
    const v = video();
    if (!v || !clip || v.readyState < 1) return;
    if (v.videoWidth) setSize({ w: v.videoWidth, h: v.videoHeight });
    if (Math.abs(v.currentTime - offset) > (playing && !held ? 1.5 : 0.05)) v.currentTime = offset;
    setPosition(v.currentTime * 1000);
  }, [clip, offset, playing, held, on]);
  useEffect(() => {
    const v = video();
    elements.current[on === 0 ? 1 : 0]?.pause();
    if (!v) return;
    if (playing && clip && !held) start(v);
    else v.pause();
  }, [playing, held, clip, start, on]);

  // Playback: the video sets the time, and past the end of a segment the next
  // one follows, on whichever camera it is.
  useEffect(() => {
    if (!playing || held) return;
    let frame = requestAnimationFrame(function tick() {
      const v = video();
      const next = () => {
        const after = list.find((s) => s.from >= (stop ?? time) - 250 && s !== current) ?? list.find((s) => s.from > time);
        const also = stop !== undefined ? list.find((s) => s !== current && s.from <= stop && s.to > stop + 500) : undefined;
        const target = also ? stop! : after?.from;
        if (target === undefined) { setPlaying(false); return; }
        setCamera((also ?? after)!.clip.camera_id);
        setTime(target);
      };
      if (!clip) { next(); return; }
      // Right after a switch the element may still hold the previous clip.
      if (v && v.readyState >= 2 && !v.seeking && v.currentSrc.includes(clip.asset_id)) {
        const now = clip.at + v.currentTime * 1000;
        setPosition(v.currentTime * 1000);
        if (v.ended || now >= stop!) { next(); return; }
        setTime(now);
      }
      frame = requestAnimationFrame(tick);
    });
    return () => cancelAnimationFrame(frame);
  }, [playing, held, list, current, clip, stop, time, on]);

  const zoom = useZoom({
    asset: clip?.asset_id, tracks, video: size,
    ms: () => { const v = video(); return v && clip && v.readyState >= 2 && v.currentSrc.includes(clip.asset_id) ? v.currentTime * 1000 : position; },
    nameOf: (tr) => { const id = tr.identities[0]; return id?.name && id.certainty !== 'unknown' ? id.name : category(tr.category); },
  }, () => { if (full) setAwake((a) => !a); else toggle(); });
  const unzoom = zoom.reset;

  const jump = useCallback((direction: 1 | -1, kind: 'clip' | 'appearance') => {
    const starts = kind === 'clip'
      ? list.map((s) => s.clip.at)
      : day.clips.flatMap((c) => c.who.filter((p) => !who || p.entity_id === who).map((p) => c.at + p.start_ms));
    const next = step(starts, time, direction);
    // Land just inside, so that the clip is the one under the playhead.
    if (next !== undefined) go(next + 1, '');
  }, [day, list, who, time, go]);

  useEffect(() => {
    const keys = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement || e.metaKey || e.ctrlKey || e.altKey) return;
      // Up and down stay with the page; Shift steps by clip.
      if (e.key === 'ArrowLeft') jump(-1, e.shiftKey ? 'clip' : 'appearance');
      else if (e.key === 'ArrowRight') jump(1, e.shiftKey ? 'clip' : 'appearance');
      else if (e.key === ' ' && !(e.target instanceof HTMLButtonElement)) setPlaying((p) => !p);
      else if (e.key === 'Escape') { setFull(false); unzoom(); }
      else return;
      e.preventDefault();
    };
    window.addEventListener('keydown', keys);
    return () => window.removeEventListener('keydown', keys);
  }, [jump, unzoom]);
  useEffect(() => {
    const left = () => { if (!document.fullscreenElement) setFull(false); };
    document.addEventListener('fullscreenchange', left);
    return () => document.removeEventListener('fullscreenchange', left);
  }, []);
  // Phones without element full screen still get the whole window.
  const toggleFull = () => {
    if (full) { if (document.fullscreenElement) void document.exitFullscreen(); }
    else void root.current?.requestFullscreen?.().catch(() => {});
    setAwake(true);
    setFull(!full);
  };

  const followed = entities.find((e) => e.id === who);
  const present = clip ? [...new Set(clip.who.map((p) => p.name ?? category(p.category)))] : [];
  return <>
    <div className="chips day-people" role="group" aria-label={t('day.follow')}>
      <button type="button" aria-pressed={!who} onClick={() => setWho('')}>{t('day.everyone')}</button>
      {entities.map((e) => <button key={e.id} type="button" aria-pressed={who === e.id} onClick={() => setWho(e.id)}>
        <span className="dot" style={{ background: colour(e.id) }} />{e.name}</button>)}
    </div>
    <div ref={root} className={full ? 'viewer full' : 'viewer'}>
      <div className="stage">
        <div ref={zoom.surface} className={zoom.zoom > 1 ? 'surface zoomed' : 'surface'} {...zoom.handlers}>
          <div ref={zoom.layer} className="layer">
            {/* Both always present: a phone only lets an element somebody started go on playing. */}
            {([0, 1] as const).map((i) => {
              const held = slot.held[i];
              const shown = i === on;
              return <video key={i} ref={(el) => { elements.current[i] = el; }} className={shown ? 'on' : 'next'} hidden={!shown || !clip}
                src={held ? `/api/v1/assets/${held.asset_id}/media` : undefined} poster={held?.thumbnail_url ?? undefined}
                playsInline preload={shown || playing ? 'auto' : 'metadata'}
                // A recording that cannot be played is passed over, not waited for.
                onError={() => { if (shown && playing && stop !== undefined) setTime(stop + 1); }}
                onLoadedMetadata={(e) => {
                  const v = e.currentTarget;
                  if (!shown) { v.currentTime = waitAt; return; }
                  if (v.videoWidth) setSize({ w: v.videoWidth, h: v.videoHeight });
                  v.currentTime = offset; setPosition(offset * 1000);
                  if (playing) start(v);
                }} />;
            })}
            {clip && <Overlay tracks={tracks} now={position} size={size} names={names} />}
          </div>
        </div>
        {!clip && <p className="empty-stage">{who ? t('day.notSeen', { name: followed?.name ?? '' }) : t('day.nothing')}</p>}
        {!hidden && (followed || clip) && <p className="badge">
          {followed && <strong><span className="dot" style={{ background: colour(who) }} />{t('day.following', { name: followed.name })} · </strong>}
          {clip ? `${nameOf(clip.camera_id)} · ${clock(time, true)}` : clock(time, true)}
        </p>}
        {/* Over the picture, so that coming and going never moves the timeline under a finger. */}
        {!hidden && others.length > 0 && !who && <div className="also" role="group" aria-label={t('day.also')}>
          {others.map((id) => <button key={id} type="button" title={`${t('day.also')} ${nameOf(id)}`} onClick={() => setCamera(id)}>⇄ {nameOf(id)}</button>)}</div>}
        {(zoom.following || zoom.zoom > 1) && <button type="button" className="unzoom" onClick={unzoom} aria-label={t('day.unzoom')} title={t('day.unzoom')}>
          {zoom.following ?? `${zoom.zoom}×`} <Icon name="close" />
        </button>}
      </div>
      <div className={hidden ? 'hud away' : 'hud'} onPointerDownCapture={() => setTouched((n) => n + 1)}>
        <div className="controls">
          <button type="button" onClick={() => jump(-1, 'clip')} aria-label={t('day.prevClip')} title={t('day.prevClip')}><Icon name="prevClip" /></button>
          <button type="button" onClick={() => jump(-1, 'appearance')} aria-label={t('day.prevAppearance')} title={t('day.prevAppearance')}><Icon name="prevSeen" /></button>
          <button type="button" className="primary" onClick={toggle} aria-label={playing ? t('day.pause') : t('day.play')} title={playing ? t('day.pause') : t('day.play')}><Icon name={playing ? 'pause' : 'play'} /></button>
          <button type="button" onClick={() => jump(1, 'appearance')} aria-label={t('day.nextAppearance')} title={t('day.nextAppearance')}><Icon name="nextSeen" /></button>
          <button type="button" onClick={() => jump(1, 'clip')} aria-label={t('day.nextClip')} title={t('day.nextClip')}><Icon name="nextClip" /></button>
          <button type="button" onClick={toggleFull} aria-label={full ? t('day.exitFull') : t('day.full')} title={full ? t('day.exitFull') : t('day.full')}><Icon name={full ? 'close' : 'full'} /></button>
        </div>
        <Strip day={day} time={time} span={span} who={who} compact={full} label={t('day.timeline')} colour={colour} clock={clock} onTime={go} onSpan={setSpan} onHold={hold} />
        <div className="chips zooms" role="group" aria-label={t('day.zoom')}>
          {ZOOMS.map(([key, value]) => <button key={key} type="button" aria-pressed={span === value} onClick={() => setSpan(value)}>{t(key)}</button>)}
          <button type="button" onClick={share}>{copied ? t('day.copied') : t('day.share')}</button>
        </div>
      </div>
    </div>
    <p className="legend muted">
      <span className="key k-clip" />{t('day.legendClip')} <span className="key k-quiet" />{t('day.legendQuiet')}
      <span className="key k-gap" />{t('day.legendGap')} <span className="key k-off" />{t('day.legendOff')}
      <span className="key k-unknown" />{t('day.legendUnknown')}
    </p>
    <p className="now-shown">{clip && <>
      {present.join(', ')}{present.length > 0 && ' · '}
      <Link to={`/clips/${clip.asset_id}?t=${Math.round(offset * 1000)}`}>{t('day.open')}</Link>
    </>}</p>
    <label className="check"><input type="checkbox" checked={names}
      onChange={() => { localStorage.setItem('hm.boxes', names ? 'off' : 'on'); setNames(!names); }} /><span>{t('clip.showNames')}</span></label>
    <ClipList list={list.map((s) => s.clip)} nameOf={nameOf} clock={clock} />
  </>;
}

function ClipList({ list, nameOf, clock }: { list: DayClip[]; nameOf: (id: string) => string; clock: (ms: number, seconds: boolean) => string }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const clips = [...new Set(list)];
  return <details onToggle={(e) => setOpen(e.currentTarget.open)}>
    <summary>{t('day.list', { n: clips.length })}</summary>
    {open && <ul className="plain day-list">{clips.map((c) => <li key={c.asset_id}>
      <Link to={`/clips/${c.asset_id}`}>{clock(c.at, true)} · {nameOf(c.camera_id)}
        {c.who.some((p) => p.name) && ` · ${[...new Set(c.who.flatMap((p) => p.name ?? []))].join(', ')}`}</Link>
    </li>)}</ul>}
  </details>;
}

export function ClipsPage() {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const date = params.get('date') ?? '', who = params.get('entity') ?? '';
  const entities = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  const q = useQuery({ queryKey: ['timeline', 'day', date], queryFn: () => api<Day>(`/day${query({ date })}`), refetchInterval: 60_000, placeholderData: keepPreviousData });
  // Where a link points; read once, afterwards the address only follows.
  const [start] = useState<Moment>(() => ({ at: params.get('t') ? Number(params.get('t')) * 1000 : null, camera: params.get('camera') ?? '' }));
  const address = useRef({ params, setParams });
  address.current = { params, setParams };
  const remember = useCallback((day: string, at: number, camera: string) => {
    const { params: now, setParams: write } = address.current;
    // A late write must not undo a change of day.
    if (now.get('date') && now.get('date') !== day) return;
    const next = new URLSearchParams(now);
    next.set('date', day);
    next.set('t', String(at));
    if (camera) next.set('camera', camera); else next.delete('camera');
    if (next.toString() !== now.toString()) write(next, { replace: true });
  }, []);
  const set = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value); else next.delete(key);
    if (key === 'date') { next.delete('t'); next.delete('camera'); }
    setParams(next, { replace: true });
  };
  const shift = (days: number) => {
    const d = new Date(`${q.data!.date}T12:00:00Z`);
    d.setUTCDate(d.getUTCDate() + days);
    set('date', d.toISOString().slice(0, 10));
  };
  return <Page title={t('nav.clips')}>
    <Status />
    {q.data && <div className="row day-date">
      <button type="button" onClick={() => shift(-1)} aria-label={t('day.prevDay')}>‹</button>
      <input type="date" aria-label={t('day.date')} value={q.data.date} onChange={(e) => e.target.value && set('date', e.target.value)} />
      <button type="button" onClick={() => shift(1)} aria-label={t('day.nextDay')}>›</button>
    </div>}
    <Loaded q={q}>{(day) => <>
      {day.clips.length === 0 && <p>{t('day.empty')} <Link to="/setup">{t('nav.setup')}</Link></p>}
      {/* A new day starts at its latest moment. */}
      <Viewer key={day.date} day={day} entities={entities.data?.items ?? []} who={who} setWho={(id) => set('entity', id)} start={start} remember={remember} />
    </>}</Loaded>
  </Page>;
}
