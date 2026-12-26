// Mirrors schemas/CONTRACT.md section 5.
export type Role = 'admin' | 'adult';
export interface Session { user: { id: string; name: string; role: Role }; csrf: string; timezone?: string }
export interface List<T> { items: T[]; next_cursor?: string | null }

export interface Policy {
  capture: boolean; analysis: boolean; identity: boolean; audio: boolean;
  describe: boolean; export: boolean; cloud_text: boolean;
}
export type Point = [number, number];
export interface Camera {
  id: string; slug: string; name: string; location: string | null; timezone: string;
  source_provider: string; source_ref: string | null; policy: Policy; masks: Point[][] | null;
  /** 0 keeps originals forever. */
  retain_days: number;
}
export type Certainty = 'confirmed' | 'likely' | 'possible' | 'unknown';
export interface IdentityRef { entity_id: string | null; name: string | null; confidence: number; certainty: Certainty }
export interface Clip {
  asset_id: string; camera_id: string; camera_name: string; start: string | null; time_basis: string;
  duration_ms: number | null; state: string;
  analysis: 'none' | 'pending' | 'partial' | 'done' | 'disabled';
  pinned: boolean; thumbnail_url: string | null; media_url: string | null;
  categories: string[]; identities: IdentityRef[]; description: string | null; episode_id: string | null;
}
export interface Box { t_ms: number; x: number; y: number; w: number; h: number; score?: number }
export interface Track {
  id: string; category: string; start_ms: number; end_ms: number; confidence: number;
  identities: IdentityRef[]; revision: number; boxes: Box[];
}
export interface ClipDetail extends Clip {
  tracks: Track[];
  transcripts: { start_ms: number; end_ms: number; text: string; language: string | null; speaker?: string | null }[];
  descriptions: { id: string; language: string; text: string; origin: 'inferred'; model: string; actions?: Action[] | null }[];
  provenance: { processor: string; version: string; model_rev: string | null; finished_at: string | null; status: string }[];
  interactions?: Interaction[] | null;
  sounds?: Sound[] | null;
}
export interface Action { actor_category: string; action: string; start_ms: number; end_ms: number; uncertain: boolean }
export interface Interaction { kind: string; subject_track_id: string; object_track_id: string; start_ms: number; end_ms: number; confidence: number }
export interface Sound { start_ms: number; end_ms: number; label: string; confidence: number }
export interface Revision {
  run_id: string; processor: string; version: string; model_rev: string; status: 'current' | 'superseded' | 'invalidated' | string;
  finished_at: string; categories: Record<string, number> | null; transcript: string; description: string;
}
export interface Coverage {
  camera_id: string; camera_name: string; from: string; to: string;
  kind: 'enumerated' | 'gap' | 'unavailable' | 'disabled' | 'paused' | 'unprocessed'; detail: string | null;
}
export interface Timeline extends List<Clip> { coverage: Coverage[] }
export interface Evidence { asset_id: string; start_ms: number; end_ms: number; camera_name: string; time: string | null }
export type Origin = 'observed' | 'inferred' | 'user_said' | 'unknown';
export interface Statement { text: string; origin: Origin; confidence: number | null; evidence?: Evidence[]; note_ids?: string[] }
export interface CoverageSummary {
  from: string; to: string; cameras: string[]; clips_total: number; clips_processed: number; limitations: string[];
}
export interface Proposal { type: string; track_id: string; entity_id: string | null; description: string }
export interface Answer {
  session_id: string; mode: 'deterministic' | 'llm_routed' | 'cloud_routed'; intent: string; language: string;
  statements: Statement[]; coverage: CoverageSummary | null; unsupported: string | null; proposal: Proposal | null;
}
export interface Episode {
  id: string; revision: number; start: string | null; end: string | null; confidence: number;
  cameras: string[]; categories: string[]; entities: IdentityRef[]; clips: Clip[]; note: string | null;
}
export type EntityKind = 'person' | 'pet' | 'visitor' | 'object';
export interface Entity { id: string; kind: EntityKind; name: string; aliases: string[] | null; samples: number }
export interface EntityDetail extends Entity {
  sightings: { asset_id: string; start: string | null; camera_name: string; confidence: number; certainty: Certainty }[];
  sample_list?: Sample[] | null;
  stated_locations?: { location: string; time: string; author: string }[] | null;
  restrictions?: Restrictions;
}
export interface Sample { id: string; kind: string; asset_id: string; start_ms: number; end_ms: number; camera_name: string; time: string }
export interface Restrictions { no_identify: boolean; no_routines: boolean }
export interface ReviewItem {
  track_id: string; asset_id: string; category: string; start: string | null; camera_name: string; candidates: IdentityRef[];
  picture: { x: number; y: number; w: number; h: number } | null;
  group: string; visit: string; auto?: boolean; labelled?: string;
}
export interface SearchItem { clip: Clip; snippet: string; source: 'description' | 'transcript' | 'label' | 'note' }
export interface SearchResult extends List<SearchItem> { mode: 'hybrid' | 'lexical' }
export interface Belief {
  entity_id: string | null; name: string; value: unknown; camera_name: string | null; location: string | null;
  observed_at: string | null; confidence: number; status: 'current' | 'stale' | 'unknown'; evidence: Evidence[] | null;
  basis?: 'user_said' | 'inferred' | 'unknown';
}
export interface State { presence: Belief[]; last_seen: Belief[] }
export interface Pattern {
  id: string; kind: string; subject: string; method: string; window_days: number; n: number;
  eligible_days: number; result: unknown; computed_at: string;
}
export interface Insight {
  id: string; kind: string; title: string; body: string; confidence: number; created_at: string; evidence: Evidence[] | null;
}
export interface StoryPart { part: 'night' | 'morning' | 'afternoon' | 'evening'; from: string; to: string; text: string; evidence: Evidence[] }
export interface Story {
  paragraphs: StoryPart[]; written_at: string | null; clips_described: number; clips_total: number; state: 'idle' | 'writing' | 'failed';
}
export interface Digest { date: string; lines: Statement[]; coverage: CoverageSummary | null; story: Story }
export interface NoteItem { name: string; quantity_text?: string }
export type NoteKind = 'note' | 'bought' | 'ran_out' | 'receipt';
export interface Note { id: string; kind: NoteKind; text: string; occurred_at: string | null; revision?: number; items?: NoteItem[] | null }
export interface Supply {
  name: string; status: 'likely_available' | 'likely_low' | 'unknown'; basis: 'user_said' | 'inferred' | 'unknown';
  since: string | null; note_ids: string[] | null; explanation: string;
}
export type Pause = 'none' | 'ingest' | 'analysis';
export interface Privacy { pause: Pause; cameras: Camera[]; cloud: CloudStatus; visitor_retention_hours: number | null }
export interface System {
  version: string;
  jobs: { processor: string; state: string; count: number; blocked_reason: string | null; oldest_age_s: number | null }[];
  storage: { volumes: { name: string; free_bytes: number; total_bytes: number; state: string; days_to_full?: number | null }[]; assets: number; bytes: number };
  adapter: { last_scan_at: string | null; last_error: string | null };
  compute: { coordinator: string; status: string };
  models: { role: string; status: string; model: string | null; detail: string | null }[];
  alerts: { code: string; severity: string; message: string; since: string }[];
}
// "job rows": not specified field by field in the contract; every field but id is optional.
export interface Job {
  id: string; processor?: string; state?: string; asset_id?: string | null; attempts?: number;
  blocked_reason?: string | null; last_error?: string | null;
}
export interface CloudStatus { configured: boolean; enabled: boolean; provider: string; model: string }
export interface CloudDispatch { at: string; model: string; sent: string }
export interface Notification {
  id: string; class: 'insight' | 'alert' | 'digest'; kind: string; ref: string; created_at: string; title: string;
}
export interface Preferences { quiet_from: string; quiet_to: string; muted: string[] | null; digest_time: string }
export interface PushKey { enabled: boolean; public_key: string }
export interface ReceiptLine { name: string; quantity_text?: string; price?: string; raw: string; low_confidence: boolean }
export interface Receipt {
  id: string; state: 'pending' | 'read' | 'confirmed' | 'failed'; items: ReceiptLine[] | null; purchased_at: string | null;
  author: string; created_at: string; note_id: string | null;
}
export interface ChatSession { id: string; created_at: string; title: string }
export interface ChatTurn { at: string; question: string; answer: Answer }
export interface Transparency {
  cameras: (Camera & { processing: string[] | null })[] | null;
  subjects: ({ id: string; name: string; kind: EntityKind; samples: number } & Restrictions)[] | null;
  retention: { visitor_retention_hours: number };
  outbound: { push: boolean; cloud: CloudStatus };
  backup: { configured: boolean; include_evidence: boolean };
  local_model_server: boolean;
}
export interface ProcessorInfo {
  name: string; version: string; model_rev: string; config_hash: string;
  used: { version: string; model_rev: string; current_results: number; old_results: number }[] | null;
}
export interface ServerEvent { type: string; ref: string | null }

export interface RingStatus {
  configured: boolean; authenticated: boolean; status: string; syncing: boolean; auto: boolean; disabled: boolean;
  blocked: string; last_cycle_at: string; allowed: string[]; events: Record<string, number>;
  days: number; batch: number; waiting: number;
}
export interface RingCamera { ref: string; name: string; has_subscription: boolean; selected: boolean; identity: boolean }
export interface Overview { clips: number; analysed: number; pending: number; failed: number; people: number; recognised: number; backup: boolean }
export interface Check { id: string; code: string; status: 'ok' | 'warn' | 'fail' | 'info'; params?: Record<string, unknown>; fix?: string }
export interface ModelRole { role: string; selected: string; options: { name: string; size_mb: number; installed: boolean }[] }
export interface DayPresence { entity_id: string | null; name: string | null; category: string; certainty: string; start_ms: number; end_ms: number }
export interface DayClip { asset_id: string; camera_id: string; at: number; duration_ms: number; thumbnail_url: string | null; who: DayPresence[] }
export interface DayCoverage { camera_id: string; from: number; to: number; kind: string }
export interface Day { date: string; from: number; to: number; cameras: { id: string; name: string }[]; clips: DayClip[]; coverage: DayCoverage[] }
