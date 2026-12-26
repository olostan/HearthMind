// What the timeline plays and jumps between.
import type { DayClip } from '../api/types';

export interface Segment { clip: DayClip; from: number; to: number }

/** The stretches worth playing: every clip, or only where one subject is on screen. */
export function segments(clips: DayClip[], who: string): Segment[] {
  const out: Segment[] = [];
  for (const clip of clips) {
    if (!who) {
      out.push({ clip, from: clip.at, to: clip.at + Math.max(clip.duration_ms, 1000) });
      continue;
    }
    const spans = clip.who.filter((p) => p.entity_id === who).sort((a, b) => a.start_ms - b.start_ms);
    let last: Segment | undefined;
    for (const p of spans) {
      // A little lead-in, and no flicker when the tracker loses them for a moment.
      const from = clip.at + Math.max(0, p.start_ms - 1500), to = clip.at + p.end_ms + 500;
      if (last && from <= last.to + 3000) last.to = Math.max(last.to, to);
      else out.push(last = { clip, from, to });
    }
  }
  return out.sort((a, b) => a.from - b.from);
}

/** The segment to show at a moment: on the chosen camera if it has one, else the latest to start. */
export function at(list: Segment[], time: number, camera: string): Segment | undefined {
  const here = list.filter((s) => s.from <= time && time < s.to);
  return here.find((s) => s.clip.camera_id === camera) ?? here.at(-1);
}

/** Where "previous" or "next" goes; undefined at either end of the day. */
export function step(starts: number[], time: number, direction: 1 | -1): number | undefined {
  const sorted = [...starts].sort((a, b) => a - b);
  // Going back from just after a start goes to the one before it.
  return direction > 0 ? sorted.find((s) => s > time + 500) : sorted.reverse().find((s) => s < time - 2000);
}
