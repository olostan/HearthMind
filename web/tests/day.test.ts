import { describe, expect, it } from 'vitest';
import type { DayClip } from '../src/api/types';
import { at, segments, step } from '../src/lib/day';

const clip = (id: string, camera: string, start: number, who: [string, number, number][] = []): DayClip => ({
  asset_id: id, camera_id: camera, at: start, duration_ms: 20_000, thumbnail_url: null,
  who: who.map(([e, a, b]) => ({ entity_id: e, name: e, category: 'person', certainty: 'likely', start_ms: a, end_ms: b })),
});

describe('timeline', () => {
  const clips = [clip('a', 'living', 0, [['ann', 2000, 5000], ['ann', 7000, 9000]]), clip('b', 'tv', 60_000, [['bo', 0, 4000]]), clip('c', 'kids', 90_000, [['ann', 10_000, 12_000]])];

  it('follows one subject across cameras and joins brief losses', () => {
    expect(segments(clips, 'ann').map((s) => [s.clip.asset_id, s.from, s.to])).toEqual([['a', 500, 9500], ['c', 98_500, 102_500]]);
    expect(segments(clips, '')).toHaveLength(3);
  });

  it('prefers the chosen camera when two recorded the same moment', () => {
    const both = segments([clip('a', 'living', 0), clip('b', 'tv', 5000)], '');
    expect(at(both, 6000, 'living')?.clip.asset_id).toBe('a');
    expect(at(both, 6000, '')?.clip.asset_id).toBe('b');
    expect(at(both, 50_000, '')).toBeUndefined();
  });

  it('steps to the neighbouring start and stops at the ends', () => {
    expect(step([0, 60_000, 90_000], 61_000, 1)).toBe(90_000);
    expect(step([0, 60_000, 90_000], 61_000, -1)).toBe(0);
    expect(step([0, 60_000, 90_000], 90_000, 1)).toBeUndefined();
  });
});
