import { afterEach, describe, expect, it } from 'vitest';
import { dayEnd, dayStart, setZone, today } from '../src/lib/format';

describe('household calendar days', () => {
  afterEach(() => setZone(undefined));

  it('uses the household zone, not the device zone', () => {
    setZone('Europe/Kyiv');
    expect(dayStart('2026-01-10')).toBe('2026-01-09T22:00:00.000Z');
    expect(dayEnd('2026-01-10')).toBe('2026-01-10T21:59:59.999Z');
    expect(today(new Date('2026-01-09T23:30:00Z'))).toBe('2026-01-10');
  });

  it('handles a day on which clocks change', () => {
    setZone('Europe/Kyiv');
    // Clocks jump from 03:00 to 04:00, so this day lasts 23 hours.
    expect(dayStart('2026-03-29')).toBe('2026-03-28T22:00:00.000Z');
    expect(dayEnd('2026-03-29')).toBe('2026-03-29T20:59:59.999Z');
  });
});
