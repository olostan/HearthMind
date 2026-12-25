import type { ServerEvent } from './types';

/** Query key roots to refetch for an event; null means refetch everything. */
export function invalidationsFor(e: ServerEvent): string[] | null {
  switch (e.type) {
    case 'asset.created':
    case 'asset.updated':
      return ['timeline', 'asset', 'review', 'search', 'digest', 'state', 'episodes', 'episode', 'entity', 'entities', 'system', 'revisions', 'coverage', 'transparency'];
    case 'episode.updated': return ['episodes', 'episode', 'timeline', 'digest'];
    case 'insight.created': return ['insights', 'digest', 'notifications'];
    case 'system.alert': return ['system', 'notifications'];
    case 'receipt.updated': return ['receipts'];
    default: return null; // resync and unknown types
  }
}

export function parseEvent(data: string): ServerEvent {
  try {
    const v = JSON.parse(data);
    if (v && typeof v.type === 'string') return v;
  } catch { /* fall through */ }
  return { type: 'resync', ref: null };
}
