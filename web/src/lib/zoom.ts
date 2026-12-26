// The geometry of zooming into a video and following somebody in it. Boxes are
// normalised to the picture; a view is `translate(x, y) scale(s)` of the stage,
// inside which the picture sits letterboxed.
export interface Size { w: number; h: number }
export interface Rect { x: number; y: number; w: number; h: number }
export interface View { s: number; x: number; y: number }
/** A point of the picture in the middle of the screen, and how far in. */
export interface Shot { u: number; v: number; s: number }

export const MAX_ZOOM = 5;
const FOLLOW_ZOOM = 4, FILL = 0.8;
export const WHOLE: Shot = { u: 0.5, v: 0.5, s: 1 };

const limit = (x: number, min: number, max: number) => Math.min(max, Math.max(min, x));

/** Where the picture is drawn inside the stage (object-fit: contain). */
export function content(stage: Size, video: Size): Rect {
  const k = Math.min(stage.w / video.w, stage.h / video.h) || 0;
  const w = video.w * k, h = video.h * k;
  return { x: (stage.w - w) / 2, y: (stage.h - h) / 2, w, h };
}

/** Keeps the picture on the screen: centred where it is smaller, edge to edge where larger. */
export function clampView(view: View, stage: Size, c: Rect): View {
  const s = limit(view.s, 1, MAX_ZOOM);
  const axis = (offset: number, room: number, start: number, length: number) =>
    s * length <= room ? (room - s * length) / 2 - s * start : limit(offset, room - s * (start + length), -s * start);
  return { s, x: axis(view.x, stage.w, c.x, c.w), y: axis(view.y, stage.h, c.y, c.h) };
}

/** Zooms by a factor, keeping what is under the point where it is. */
export function zoomAt(view: View, factor: number, px: number, py: number, stage: Size, c: Rect): View {
  const s = limit(view.s * factor, 1, MAX_ZOOM), k = s / view.s;
  return clampView({ s, x: px - (px - view.x) * k, y: py - (py - view.y) * k }, stage, c);
}

export function viewOf(shot: Shot, stage: Size, c: Rect): View {
  return clampView({ s: shot.s, x: stage.w / 2 - shot.s * (c.x + shot.u * c.w), y: stage.h / 2 - shot.s * (c.y + shot.v * c.h) }, stage, c);
}

export function shotOf(view: View, stage: Size, c: Rect): Shot {
  return { s: view.s, u: ((stage.w / 2 - view.x) / view.s - c.x) / c.w, v: ((stage.h / 2 - view.y) / view.s - c.y) / c.h };
}

/** The point of the picture under a point of the screen. */
export function pictureAt(view: View, px: number, py: number, c: Rect): { u: number; v: number } {
  return { u: ((px - view.x) / view.s - c.x) / c.w, v: ((py - view.y) / view.s - c.y) / c.h };
}

/** The shot in which a box takes 80% of the screen. */
export function frame(box: Rect, stage: Size, c: Rect): Shot {
  const s = FILL * Math.min(stage.w / Math.max(1, box.w * c.w), stage.h / Math.max(1, box.h * c.h));
  return { u: box.x + box.w / 2, v: box.y + box.h / 2, s: limit(s, 1, FOLLOW_ZOOM) };
}

/** Boxes change size all the time; the zoom follows only a change worth following. */
export function steady(held: number, next: number): number {
  return Math.abs(next / held - 1) > 0.15 ? next : held;
}

/** One animation step towards a shot: the aim moves faster than the zoom. */
export function approach(now: Shot, goal: Shot, seconds: number): Shot {
  const pan = 1 - Math.exp(-seconds / 0.45), zoom = 1 - Math.exp(-seconds / 0.9);
  return { u: now.u + (goal.u - now.u) * pan, v: now.v + (goal.v - now.v) * pan, s: now.s * Math.pow(goal.s / now.s, zoom) };
}

export function union(boxes: Rect[]): Rect | null {
  if (!boxes.length) return null;
  const x = Math.min(...boxes.map((b) => b.x)), y = Math.min(...boxes.map((b) => b.y));
  return { x, y, w: Math.max(...boxes.map((b) => b.x + b.w)) - x, h: Math.max(...boxes.map((b) => b.y + b.h)) - y };
}

/** How much of the smaller box lies inside the other. */
export function overlap(a: Rect, b: Rect): number {
  const w = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x), h = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y);
  return w > 0 && h > 0 ? (w * h) / Math.min(a.w * a.h, b.w * b.h) : 0;
}

/**
 * The tracker sometimes holds two tracks on one person, or starts a new one while
 * the old box still lingers. One name in two overlapping boxes is one person: the
 * box seen nearest to now stays, then the larger one.
 */
export function single<M extends { who: string | null; box: Rect & { t_ms: number } }>(marks: M[], now: number): M[] {
  const better = [...marks].sort((a, b) => Math.abs(a.box.t_ms - now) - Math.abs(b.box.t_ms - now) || b.box.w * b.box.h - a.box.w * a.box.h);
  const kept: M[] = [];
  for (const m of better) if (!m.who || !kept.some((k) => k.who === m.who && overlap(k.box, m.box) > 0.25)) kept.push(m);
  return marks.filter((m) => kept.includes(m));
}
