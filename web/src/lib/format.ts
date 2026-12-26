export function offset(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}
export function bytes(n: number): string {
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1000 && i < u.length - 1) { n /= 1000; i++; }
  return `${n >= 100 || i === 0 ? Math.round(n) : n.toFixed(1)} ${u[i]}`;
}
export function age(seconds: number | null): string {
  if (seconds === null) return '—';
  if (seconds < 90) return `${Math.round(seconds)} s`;
  if (seconds < 5400) return `${Math.round(seconds / 60)} min`;
  return `${Math.round(seconds / 3600)} h`;
}
export const percent = (x: number) => `${Math.round(x * 100)}%`;
// Calendar days and clock times are those of the household, not of the device
// that happens to be looking. Undefined means the device zone.
let zone: string | undefined;
export function setZone(z: string | undefined) { zone = z || undefined; }
export const getZone = () => zone;

function wallClock(at: number): number {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: zone, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit',
  }).formatToParts(at);
  const n = (type: string) => Number(parts.find((p) => p.type === type)!.value);
  return Date.UTC(n('year'), n('month') - 1, n('day'), n('hour'), n('minute'), n('second'));
}

/** The instant at which the household clock reads the given wall time. */
function instant(date: string, h: number, m: number, s: number, ms: number): string {
  const [y, mo, d] = date.split('-').map(Number);
  const wall = Date.UTC(y, mo - 1, d, h, m, s);
  const offset = (at: number) => wallClock(at) - at;
  // The second step settles days on which the offset changes.
  const first = wall - offset(wall);
  return new Date(wall - offset(first) + ms).toISOString();
}
/** Household calendar day boundaries as RFC 3339. */
export function dayStart(date: string): string | undefined {
  return date ? instant(date, 0, 0, 0, 0) : undefined;
}
export function dayEnd(date: string): string | undefined {
  return date ? instant(date, 23, 59, 59, 999) : undefined;
}
export function today(now = new Date()): string {
  return new Date(wallClock(now.getTime())).toISOString().slice(0, 10);
}
/** The instant at which the household clock reads `HH:MM` on a given day. */
export function atTime(date: string, time: string): string {
  const [h, m] = time.split(':').map(Number);
  return instant(date, h, m, 0, 0);
}
/** Base64url (as used for push keys) to bytes. */
export function base64UrlBytes(s: string): Uint8Array<ArrayBuffer> {
  const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(s.length / 4) * 4, '='));
  const out = new Uint8Array(new ArrayBuffer(bin.length));
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}
/** Parses "name, quantity" lines. */
export function parseItems(text: string): { name: string; quantity_text?: string }[] {
  return text.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => {
    const i = l.indexOf(',');
    if (i < 0) return { name: l };
    const q = l.slice(i + 1).trim();
    return q ? { name: l.slice(0, i).trim(), quantity_text: q } : { name: l.slice(0, i).trim() };
  });
}
export const clamp01 = (x: number) => Math.min(1, Math.max(0, x));
type Sampled = { t_ms: number; x?: number; y?: number; w?: number; h?: number };
const SIDES = ['x', 'y', 'w', 'h'] as const;

/**
 * Where a track's box is at a playback time. Boxes are sampled a few times a
 * second, so between two samples the box glides, a little averaged with its
 * neighbours to take the shake out, and a missed sample or two is bridged.
 * Before the first and after the last it stays only for one sampling step.
 */
export function boxAt<T extends Sampled>(boxes: T[], ms: number, tolerance = 400, bridge = 1200): T | null {
  let before = -1, after = -1;
  for (let i = 0; i < boxes.length; i++) {
    const t = boxes[i]!.t_ms;
    if (t <= ms && (before < 0 || t > boxes[before]!.t_ms)) before = i;
    if (t >= ms && (after < 0 || t < boxes[after]!.t_ms)) after = i;
  }
  const a = boxes[before], b = boxes[after];
  if (!a || !b || b.t_ms - a.t_ms > bridge) {
    const near = [a, b].filter((c): c is T => !!c && Math.abs(c.t_ms - ms) <= tolerance);
    return near.sort((p, q) => Math.abs(p.t_ms - ms) - Math.abs(q.t_ms - ms))[0] ?? null;
  }
  const part = b.t_ms === a.t_ms ? 0 : (ms - a.t_ms) / (b.t_ms - a.t_ms);
  const calm = (i: number, side: (typeof SIDES)[number]) => {
    const here = boxes[i]!;
    const next = [boxes[i - 1], boxes[i + 1]].filter((c): c is T => !!c && Math.abs(c.t_ms - here.t_ms) <= 500);
    return next.length === 2 ? (next[0]![side]! + 2 * here[side]! + next[1]![side]!) / 4 : here[side]!;
  };
  const out = { ...a, t_ms: ms };
  for (const side of SIDES) if (a[side] !== undefined) out[side] = calm(before, side) * (1 - part) + calm(after, side) * part;
  return out;
}

const HOLD = 400, FADE = 1000;

/** The box to draw: once the object is lost, its last box fades away rather than blinking out. */
export function fading<T extends Sampled>(boxes: T[], ms: number): { box: T; opacity: number } | null {
  const seen = boxAt(boxes, ms);
  if (seen) return { box: seen, opacity: 1 };
  let last: T | null = null;
  for (const b of boxes) if (b.t_ms <= ms && (!last || b.t_ms > last.t_ms)) last = b;
  const opacity = last ? 1 - (ms - last.t_ms - HOLD) / FADE : 0;
  return last && opacity > 0 ? { box: last, opacity } : null;
}
