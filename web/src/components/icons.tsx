// Player icons drawn as shapes: the emoji characters render differently on every phone.
const SHAPES = {
  play: 'M7 4l13 8-13 8z',
  pause: 'M6 4h4v16H6zM14 4h4v16h-4z',
  prevClip: 'M5 5h3v14H5zM20 5v14L9 12z',
  nextClip: 'M16 5h3v14h-3zM4 5v14l11-7z',
  prevSeen: 'M9 6l-7 6 7 6v-3l-3.5-3L9 9zM16.5 5a3 3 0 1 1 0 6 3 3 0 0 1 0-6zM11 19c0-3.300 2.500-6 5.500-6s5.500 2.700 5.500 6z',
  nextSeen: 'M15 6l7 6-7 6v-3l3.500-3L15 9zM7.500 5a3 3 0 1 1 0 6 3 3 0 0 1 0-6zM2 19c0-3.300 2.500-6 5.500-6s5.500 2.700 5.500 6z',
  full: 'M4 4h6v2H6v4H4zM14 4h6v6h-2V6h-4zM4 14h2v4h4v2H4zM18 14h2v6h-6v-2h4z',
  close: 'M6.400 5L12 10.600 17.600 5 19 6.400 13.400 12 19 17.600 17.600 19 12 13.400 6.400 19 5 17.600 10.600 12 5 6.400z',
} as const;

export function Icon({ name }: { name: keyof typeof SHAPES }) {
  return <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true"><path d={SHAPES[name]} /></svg>;
}
