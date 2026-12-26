// Which track somebody tapped, and where the same subject is a moment later.
import type { Track } from '../api/types';
import { boxAt } from './format';
import { union, type Rect } from './zoom';

export interface Subject { asset: string; track: string; entity: string | null; category: string; u: number; v: number }

const FOLLOWABLE = ['person', 'cat', 'dog'];
const nameOf = (t: Track) => (t.identities[0]?.certainty === 'unknown' ? null : t.identities[0]?.entity_id ?? null);
const distance = (b: Rect, u: number, v: number) => Math.hypot(b.x + b.w / 2 - u, b.y + b.h / 2 - v);

/** The smallest box under a finger; `slack` forgives a near miss. */
export function pick(tracks: Track[], now: number, u: number, v: number, slack: number): { track: Track; box: Rect } | null {
  let best: { track: Track; box: Rect } | null = null;
  for (const track of tracks) {
    const box = FOLLOWABLE.includes(track.category) ? boxAt(track.boxes, now) : null;
    if (!box || u < box.x - slack || u > box.x + box.w + slack || v < box.y - slack || v > box.y + box.h + slack) continue;
    if (!best || box.w * box.h < best.box.w * best.box.h) best = { track, box };
  }
  return best;
}

export function subjectOf(asset: string, track: Track, box: Rect): Subject {
  return { asset, track: track.id, entity: nameOf(track), category: track.category, u: box.x + box.w / 2, v: box.y + box.h / 2 };
}

/**
 * The subject at a moment: its own track, else another with the same name, else
 * (without a name) one that carries on close by. `area` covers what it does over
 * the next moment too, so that the frame leads the movement.
 */
export function locate(tracks: Track[], asset: string, subject: Subject, now: number): { area: Rect; subject: Subject } | null {
  const near = tracks.flatMap((track) => {
    const box = boxAt(track.boxes, now);
    if (!box || track.category !== subject.category) return [];
    const own = asset === subject.asset && track.id === subject.track;
    const same = subject.entity ? nameOf(track) === subject.entity : asset === subject.asset && distance(box, subject.u, subject.v) < 0.15;
    return own || same ? [{ track, box, rank: own ? -1 : distance(box, subject.u, subject.v) }] : [];
  }).sort((a, b) => a.rank - b.rank)[0];
  if (!near) return null;
  const area = union([near.box, ...near.track.boxes.filter((b) => b.t_ms >= now - 600 && b.t_ms <= now + 1500)])!;
  return { area, subject: { ...subject, asset, track: near.track.id, u: near.box.x + near.box.w / 2, v: near.box.y + near.box.h / 2 } };
}
