// Pinch, drag and tap on the video, and the camera that follows a tapped box.
import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import type { Track } from '../api/types';
import { locate, pick, subjectOf, type Subject } from '../lib/follow';
import { WHOLE, approach, clampView, content, frame, pictureAt, shotOf, steady, viewOf, zoomAt, type Shot, type Size, type View } from '../lib/zoom';

interface Scene { asset: string | undefined; tracks: Track[]; video: Size; ms: () => number; nameOf: (t: Track) => string }

export function useZoom(scene: Scene, tap: () => void) {
  const surface = useRef<HTMLDivElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const view = useRef<View>({ s: 1, x: 0, y: 0 });
  const subject = useRef<Subject | null>(null);
  const goal = useRef<Shot>(WHOLE);
  const seen = useRef(0);
  const returning = useRef(false);
  const [following, setFollowing] = useState<string | null>(null);
  const [zoom, setZoom] = useState(1);
  const latest = useRef({ scene, tap });
  latest.current = { scene, tap };

  const measure = useCallback(() => {
    const el = surface.current!;
    const stage = { w: el.clientWidth, h: el.clientHeight };
    return { stage, c: content(stage, latest.current.scene.video) };
  }, []);
  const show = useCallback((next: View) => {
    view.current = next;
    if (layer.current) layer.current.style.transform = next.s > 1.001 ? `translate(${next.x}px, ${next.y}px) scale(${next.s})` : '';
    // Outlines and names keep their size on screen.
    surface.current?.style.setProperty('--zoom', String(next.s));
    setZoom(Math.round(next.s * 4) / 4);
  }, []);
  const drop = useCallback(() => { subject.current = null; setFollowing(null); returning.current = false; }, []);
  const reset = useCallback(() => { drop(); returning.current = true; }, [drop]);

  useEffect(() => {
    let last = performance.now();
    let frameId = requestAnimationFrame(function tick(at) {
      frameId = requestAnimationFrame(tick);
      const seconds = Math.min(0.1, (at - last) / 1000);
      last = at;
      if (!subject.current && !returning.current) return;
      const { stage, c } = measure();
      if (!c.w) return;
      const s = latest.current.scene;
      const found = subject.current && s.asset ? locate(s.tracks, s.asset, subject.current, s.ms()) : null;
      if (found) {
        subject.current = found.subject;
        const next = frame(found.area, stage, c);
        goal.current = { ...next, s: steady(goal.current.s, next.s) };
        seen.current = at;
      } else if (!subject.current || at - seen.current > 1200) {
        // Gone for a while: back out, and wait there for it to come back.
        goal.current = WHOLE;
      }
      const moved = viewOf(approach(shotOf(view.current, stage, c), goal.current, seconds), stage, c);
      if (returning.current && moved.s < 1.01) { returning.current = false; show(clampView({ s: 1, x: 0, y: 0 }, stage, c)); return; }
      show(moved);
    });
    return () => cancelAnimationFrame(frameId);
  }, [measure, show]);

  // Turning the phone or entering full screen changes the stage under the view.
  useEffect(() => {
    const watch = new ResizeObserver(() => { if (view.current.s > 1) { const { stage, c } = measure(); show(clampView(view.current, stage, c)); } });
    watch.observe(surface.current!);
    return () => watch.disconnect();
  }, [measure, show]);

  // A trackpad pinch arrives as a wheel with Ctrl held.
  useEffect(() => {
    const el = surface.current!;
    const wheel = (e: WheelEvent) => {
      if (!e.ctrlKey) return;
      e.preventDefault();
      const box = el.getBoundingClientRect(), { stage, c } = measure();
      drop();
      show(zoomAt(view.current, Math.exp(-e.deltaY * 0.01), e.clientX - box.left, e.clientY - box.top, stage, c));
    };
    el.addEventListener('wheel', wheel, { passive: false });
    return () => el.removeEventListener('wheel', wheel);
  }, [measure, show, drop]);

  const pointers = useRef(new Map<number, { x: number; y: number }>());
  const moved = useRef(0);
  const local = (e: ReactPointerEvent) => {
    const box = surface.current!.getBoundingClientRect();
    return { x: e.clientX - box.left, y: e.clientY - box.top };
  };
  const handlers = {
    onPointerDown: (e: ReactPointerEvent) => {
      e.currentTarget.setPointerCapture?.(e.pointerId);
      if (!pointers.current.size) moved.current = 0;
      pointers.current.set(e.pointerId, local(e));
      if (pointers.current.size > 1) moved.current = Infinity;
    },
    onPointerMove: (e: ReactPointerEvent) => {
      const before = pointers.current.get(e.pointerId);
      if (!before) return;
      const now = local(e);
      const other = [...pointers.current].find(([id]) => id !== e.pointerId)?.[1];
      pointers.current.set(e.pointerId, now);
      moved.current += Math.hypot(now.x - before.x, now.y - before.y);
      if (moved.current < 8 || (!other && view.current.s <= 1)) return;
      const { stage, c } = measure();
      drop();
      let next = view.current;
      if (other) {
        const spread = (p: { x: number; y: number }) => Math.max(20, Math.hypot(p.x - other.x, p.y - other.y));
        next = zoomAt(next, spread(now) / spread(before), (now.x + other.x) / 2, (now.y + other.y) / 2, stage, c);
      }
      const share = other ? 0.5 : 1;
      show(clampView({ s: next.s, x: next.x + (now.x - before.x) * share, y: next.y + (now.y - before.y) * share }, stage, c));
    },
    onPointerUp: (e: ReactPointerEvent) => {
      const tapped = pointers.current.size === 1 && moved.current < 8;
      pointers.current.delete(e.pointerId);
      if (!tapped) return;
      const { c } = measure(), p = local(e), s = latest.current.scene;
      const on = pictureAt(view.current, p.x, p.y, c);
      const hit = c.w && s.asset ? pick(s.tracks, s.ms(), on.u, on.v, 16 / (c.w * view.current.s)) : null;
      if (hit && subject.current?.track !== hit.track.id) {
        subject.current = subjectOf(s.asset!, hit.track, hit.box);
        returning.current = false;
        goal.current = { ...WHOLE, s: view.current.s };
        seen.current = performance.now();
        setFollowing(s.nameOf(hit.track));
      } else if (subject.current) reset();
      else latest.current.tap();
    },
    onPointerCancel: (e: ReactPointerEvent) => { pointers.current.delete(e.pointerId); },
  };

  return { surface, layer, handlers, following, zoom, reset };
}
