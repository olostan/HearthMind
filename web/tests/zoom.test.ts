import { describe, expect, it } from 'vitest';
import type { Track } from '../src/api/types';
import { locate, pick, subjectOf } from '../src/lib/follow';
import { boxAt, fading } from '../src/lib/format';
import { clampView, content, frame, pictureAt, single, steady, viewOf, zoomAt } from '../src/lib/zoom';

const stage = { w: 400, h: 400 }, c = content(stage, { w: 1600, h: 900 });

describe('zoom', () => {
  it('letterboxes the picture and keeps the whole view centred', () => {
    expect(c).toEqual({ x: 0, y: 87.5, w: 400, h: 225 });
    expect(clampView({ s: 1, x: 50, y: -50 }, stage, c)).toEqual({ s: 1, x: 0, y: 0 });
  });
  it('keeps the point under the fingers and never shows past an edge', () => {
    const view = zoomAt({ s: 1, x: 0, y: 0 }, 2, 200, 200, stage, c);
    expect(pictureAt(view, 200, 200, c)).toEqual({ u: 0.5, v: 0.5 });
    expect(clampView({ s: 2, x: 999, y: 0 }, stage, c).x).toBeCloseTo(0);
  });
  it('frames a box, limits the zoom and ignores small changes of size', () => {
    const shot = frame({ x: 0.4, y: 0.25, w: 0.2, h: 0.5 }, stage, c);
    expect(shot.s).toBeCloseTo(0.8 * 400 / 112.5);
    expect(frame({ x: 0, y: 0, w: 0.01, h: 0.01 }, stage, c).s).toBe(4);
    expect(viewOf({ u: 0, v: 0.5, s: 2 }, stage, c).x).toBeCloseTo(0);
    expect(steady(2, 2.2)).toBe(2);
    expect(steady(2, 3)).toBe(3);
  });
  it('shows one box for one name, but keeps people who are apart', () => {
    const mark = (who: string | null, x: number, t = 0) => ({ who, box: { t_ms: t, x, y: 0, w: 0.1, h: 0.2 } });
    expect(single([mark('a', 0.1, 300), mark('a', 0.15)], 0)).toEqual([mark('a', 0.15)]);
    expect(single([mark('a', 0.1), mark('a', 0.6)], 0)).toHaveLength(2);
    expect(single([mark(null, 0.1), mark(null, 0.1)], 0)).toHaveLength(2);
  });
});

const track = (id: string, entity: string | null, x: number): Track => ({
  id, category: 'person', boxes: [{ t_ms: 0, x, y: 0.2, w: 0.1, h: 0.4 }, { t_ms: 1000, x: x + 0.1, y: 0.2, w: 0.1, h: 0.4 }],
  identities: entity ? [{ entity_id: entity, name: entity, certainty: 'likely' }] : [],
} as unknown as Track);

describe('follow', () => {
  const tracks = [track('t1', 'alex', 0.1), track('t2', null, 0.7)];
  it('picks the box under the finger, or nothing', () => {
    expect(pick(tracks, 0, 0.15, 0.4, 0.02)?.track.id).toBe('t1');
    expect(pick(tracks, 0, 0.5, 0.4, 0.02)).toBeNull();
  });
  it('leads the movement and carries on to another track of the same name', () => {
    const subject = subjectOf('a', tracks[0]!, tracks[0]!.boxes[0]!);
    expect(locate(tracks, 'a', subject, 0)?.area.w).toBeCloseTo(0.2);
    expect(locate([track('t9', 'alex', 0.5)], 'b', subject, 0)?.subject.track).toBe('t9');
    expect(locate([track('t9', null, 0.5)], 'b', subject, 0)).toBeNull();
    expect(locate(tracks, 'a', subject, 9000)).toBeNull();
  });
});

describe('boxes between samples', () => {
  const box = (t_ms: number, x: number) => ({ t_ms, x, y: 0, w: 0.1, h: 0.2 });
  it('glides, bridges a short gap and lets go after a long one', () => {
    expect(boxAt([box(0, 0.1), box(200, 0.3)], 100)?.x).toBeCloseTo(0.2);
    expect(boxAt([box(0, 0.1), box(1000, 0.3)], 500)?.x).toBeCloseTo(0.2);
    expect(boxAt([box(0, 0.1), box(3000, 0.3)], 1500)).toBeNull();
    expect(boxAt([box(0, 0.1), box(3000, 0.3)], 300)?.x).toBe(0.1);
  });
});

describe('a lost box', () => {
  const boxes = [{ t_ms: 1000, x: 0.1, y: 0, w: 0.1, h: 0.2 }];
  it('stays, fades, then goes; never appears before it was seen', () => {
    expect(fading(boxes, 1300)?.opacity).toBe(1);
    expect(fading(boxes, 1900)?.opacity).toBeCloseTo(0.5);
    expect(fading(boxes, 2500)).toBeNull();
    expect(fading(boxes, 100)).toBeNull();
  });
});
