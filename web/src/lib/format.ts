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
/** Boxes of a track nearest to a playback time, if within one sampling step. */
export function boxAt<T extends { t_ms: number }>(boxes: T[], ms: number, tolerance = 400): T | null {
  let best: T | null = null;
  for (const b of boxes) if (!best || Math.abs(b.t_ms - ms) < Math.abs(best.t_ms - ms)) best = b;
  return best && Math.abs(best.t_ms - ms) <= tolerance ? best : null;
}
