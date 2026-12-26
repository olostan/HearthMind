// The scrolling day: one lane per camera under a fixed playhead. It is drawn on a
// canvas because a day holds hundreds of clips; the buttons and the list around it
// carry the same controls for keyboards and screen readers.
import { useEffect, useRef, useState } from 'react';
import type { Day } from '../api/types';

export const MIN_SPAN = 60_000, MAX_SPAN = 86_400_000;
export const SUBJECTS = ['#4c9aff', '#ff6fae', '#ffb020', '#38d39f', '#b58cff', '#ff7a59', '#4dd0e1', '#c5d86d'];
const HUES = [28, 215, 140, 285, 0, 180];
const clamp = (span: number) => Math.min(MAX_SPAN, Math.max(MIN_SPAN, span));

interface Props {
  day: Day; time: number; span: number; who: string; compact: boolean; label: string;
  colour: (entity: string | null) => string; clock: (ms: number, seconds: boolean) => string;
  onTime: (time: number, camera?: string) => void; onSpan: (span: number) => void;
  /** A finger is on the timeline, or has left it. */
  onHold: (held: boolean) => void;
}

export function Strip({ day, time, span, who, compact, label, colour, clock, onTime, onSpan, onHold }: Props) {
  const ref = useRef<HTMLCanvasElement>(null);
  const images = useRef(new Map<string, HTMLImageElement>());
  const [loaded, setLoaded] = useState(0);
  const [width, setWidth] = useState(0);
  const top = compact ? 18 : 22, lane = compact ? 12 : 76;
  const height = top + lane * Math.max(1, day.cameras.length) + 4;

  useEffect(() => {
    const el = ref.current!;
    const watch = new ResizeObserver(() => setWidth(el.clientWidth));
    watch.observe(el);
    return () => watch.disconnect();
  }, []);

  useEffect(() => {
    const el = ref.current, x = el?.getContext('2d');
    if (!el || !x || !width) return;
    const ratio = devicePixelRatio || 1;
    el.width = width * ratio; el.height = height * ratio;
    x.setTransform(ratio, 0, 0, ratio, 0, 0);
    const from = time - span / 2;
    const X = (t: number) => ((t - from) / span) * width;
    const seen = (a: number, w: number) => a < width && a + w > 0;
    x.fillStyle = '#15181d'; x.fillRect(0, 0, width, height);
    const every = [10e3, 30e3, 60e3, 300e3, 600e3, 1800e3, 3600e3, 7200e3, 10800e3].find((s) => (s / span) * width > 64) ?? 21600e3;
    x.font = '11px system-ui';
    for (let t = day.from + Math.ceil((from - day.from) / every) * every; t < from + span; t += every) {
      x.fillStyle = '#343b45'; x.fillRect(X(t), top - 4, 1, height);
      x.fillStyle = '#8b93a0'; x.fillText(clock(t, every < 60e3), X(t) + 3, top - 8);
    }
    day.cameras.forEach((camera, i) => {
      const y = top + i * lane, h = lane - 4;
      // Darkest: nothing is known. Lighter: the camera was on and nothing moved.
      x.fillStyle = '#0b0d10'; x.fillRect(0, y + 2, width, h);
      const spans = day.coverage.filter((c) => c.camera_id === camera.id);
      for (const kind of ['enumerated', 'gap', 'offline', 'disabled']) {
        for (const c of spans.filter((s) => s.kind === kind)) {
          const a = X(c.from), w = Math.max(kind === 'gap' ? 3 : 1, X(c.to) - a);
          if (!seen(a, w)) continue;
          x.fillStyle = kind === 'enumerated' ? '#2a313b' : kind === 'gap' ? '#4a5568' : '#5a2a2e';
          x.fillRect(a, y + 2, w, h);
          if (kind === 'gap') {
            x.save(); x.beginPath(); x.rect(a, y + 2, w, h); x.clip(); x.strokeStyle = '#a7b0bd'; x.beginPath();
            for (let k = Math.max(a, 0) - h; k < Math.min(a + w, width); k += 6) { x.moveTo(k, y + 2 + h); x.lineTo(k + h, y + 2); }
            x.stroke(); x.restore();
          }
        }
      }
      const tall = compact ? h : 44;
      for (const clip of day.clips) {
        if (clip.camera_id !== camera.id) continue;
        const a = X(clip.at), w = Math.max(2, X(clip.at + clip.duration_ms) - a);
        if (!seen(a, w)) continue;
        x.globalAlpha = !who || clip.who.some((p) => p.entity_id === who) ? 1 : 0.25;
        x.fillStyle = `hsl(${HUES[i % HUES.length]} 55% 55%)`; x.fillRect(a, y + 2, w, tall);
        if (!compact && w >= 58 && clip.thumbnail_url) {
          let image = images.current.get(clip.thumbnail_url);
          if (!image) {
            image = new Image(); image.onload = () => setLoaded((n) => n + 1); image.src = clip.thumbnail_url;
            images.current.set(clip.thumbnail_url, image);
          }
          if (image.complete && image.naturalWidth) {
            const tw = (tall * image.naturalWidth) / image.naturalHeight;
            x.save(); x.beginPath(); x.rect(a + 1, y + 3, w - 2, tall - 2); x.clip();
            for (let k = Math.max(a, a + Math.floor(-a / tw) * tw); k < Math.min(a + w, width); k += tw) x.drawImage(image, k, y + 2, tw, tall);
            x.restore();
          }
        }
        if (!compact) {
          const people = [...new Set(clip.who.map((p) => p.entity_id))];
          const thick = Math.max(2, Math.min(6, 24 / Math.max(1, people.length)));
          people.forEach((person, n) => {
            x.fillStyle = colour(person);
            for (const p of clip.who.filter((q) => q.entity_id === person)) {
              x.fillRect(X(clip.at + p.start_ms), y + 2 + tall + 2 + n * thick, Math.max(2, X(clip.at + p.end_ms) - X(clip.at + p.start_ms)), thick - 1);
            }
          });
        }
        x.globalAlpha = 1;
      }
      if (!compact) {
        x.fillStyle = '#000b'; x.fillRect(4, y + 5, x.measureText(camera.name).width + 10, 16);
        x.fillStyle = '#fff'; x.fillText(camera.name, 9, y + 17);
      }
    });
    // The path of the followed subject from room to room.
    if (who) {
      const path = day.clips.flatMap((c) => {
        const i = day.cameras.findIndex((m) => m.id === c.camera_id);
        return c.who.filter((p) => p.entity_id === who).map((p) => ({ i, a: c.at + p.start_ms, b: c.at + p.end_ms }));
      }).sort((a, b) => a.a - b.a);
      x.strokeStyle = colour(who); x.lineWidth = 2; x.beginPath();
      path.forEach((p, k) => {
        const y = top + p.i * lane + (compact ? lane / 2 : 24);
        const prev = path[k - 1];
        if (prev && p.a - prev.b < 300_000) x.lineTo(X(p.a), y); else x.moveTo(X(p.a), y);
        x.lineTo(X(p.b), y);
      });
      x.stroke(); x.lineWidth = 1;
    }
    x.fillStyle = '#ff4d4d'; x.fillRect(width / 2 - 1, 0, 2, height);
    const now = clock(time, true), w = x.measureText(now).width + 12;
    x.fillRect(width / 2 - w / 2, 0, w, top - 6);
    x.fillStyle = '#fff'; x.fillText(now, width / 2 - w / 2 + 6, top - 9);
  }, [day, time, span, who, compact, width, height, top, lane, loaded, colour, clock]);

  // Drag to move through time, pinch or wheel to zoom, tap to go there.
  const pointers = useRef(new Map<number, number>());
  const gesture = useRef({ moved: 0, pinch: 0 });
  const latest = useRef({ time, span });
  latest.current = { time, span };
  useEffect(() => {
    const el = ref.current!;
    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      const { time: t, span: s } = latest.current;
      if (e.shiftKey || Math.abs(e.deltaX) > Math.abs(e.deltaY)) onTime(t + ((e.deltaX || e.deltaY) / el.clientWidth) * s);
      else onSpan(clamp(s * Math.exp(e.deltaY * 0.002)));
    };
    el.addEventListener('wheel', wheel, { passive: false });
    return () => el.removeEventListener('wheel', wheel);
  }, [onTime, onSpan]);

  return <canvas ref={ref} className="strip-canvas" style={{ height }} role="img" aria-label={label}
    onPointerDown={(e) => {
      e.currentTarget.setPointerCapture(e.pointerId);
      pointers.current.set(e.pointerId, e.clientX);
      gesture.current.moved = 0;
      onHold(true);
      const [a, b] = [...pointers.current.values()];
      if (b !== undefined) gesture.current.pinch = Math.abs(a! - b) * span;
    }}
    onPointerMove={(e) => {
      const last = pointers.current.get(e.pointerId);
      if (last === undefined) return;
      const moved = e.clientX - last;
      pointers.current.set(e.pointerId, e.clientX);
      gesture.current.moved += Math.abs(moved);
      const [a, b] = [...pointers.current.values()];
      if (b !== undefined) onSpan(clamp(gesture.current.pinch / Math.max(20, Math.abs(a! - b))));
      else onTime(latest.current.time - (moved / e.currentTarget.clientWidth) * latest.current.span);
    }}
    onPointerUp={(e) => {
      if (gesture.current.moved < 6 && pointers.current.size === 1) {
        const box = e.currentTarget.getBoundingClientRect();
        const camera = day.cameras[Math.floor((e.clientY - box.top - top) / lane)];
        onTime(time + ((e.clientX - box.left) / box.width - 0.5) * span, camera?.id);
      }
      pointers.current.delete(e.pointerId);
      if (!pointers.current.size) onHold(false);
    }}
    onPointerCancel={(e) => { pointers.current.delete(e.pointerId); if (!pointers.current.size) onHold(false); }} />;
}
