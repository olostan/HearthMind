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
/** Local calendar day boundaries as RFC 3339. */
export function dayStart(date: string): string | undefined {
  return date ? new Date(`${date}T00:00:00`).toISOString() : undefined;
}
export function dayEnd(date: string): string | undefined {
  return date ? new Date(`${date}T23:59:59.999`).toISOString() : undefined;
}
export function today(now = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`;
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
