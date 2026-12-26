// Contract mock for the web app: serves dist/ and /api/v1 with synthetic data only.
import { createServer } from 'node:http';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { extname, join, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(fileURLToPath(new URL('..', import.meta.url)), 'dist');
const video = readFileSync(fileURLToPath(new URL('fixture.webm', import.meta.url)));
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png', '.webmanifest': 'application/manifest+json' };
const at = (min) => new Date(Date.now() - min * 60_000).toISOString();

function fresh() {
  const policy = { capture: true, analysis: true, identity: true, audio: false, describe: true, export: false, cloud_text: false };
  const cameras = [
    { id: 'c1', slug: 'front', name: 'Front door', location: 'Entrance', timezone: 'Europe/Kyiv', source_provider: 'ring', source_ref: 'r1', policy, masks: [], retain_days: 0 },
    { id: 'c2', slug: 'yard', name: 'Yard', location: 'Garden', timezone: 'Europe/Kyiv', source_provider: 'manual', source_ref: null, policy: { ...policy, identity: false }, masks: [], retain_days: 30 },
  ];
  const clip = (id, cam, min, extra = {}) => ({
    asset_id: id, camera_id: cam.id, camera_name: cam.name, start: at(min), time_basis: 'provider', duration_ms: 8000, state: 'AVAILABLE',
    analysis: 'done', pinned: false, thumbnail_url: `/api/v1/assets/${id}/thumbnail`, media_url: `/api/v1/assets/${id}/media`,
    categories: ['person'], identities: [{ entity_id: 'e1', name: 'Alex', confidence: 0.72, certainty: 'likely' }],
    description: 'A person walks to the door.', episode_id: 'ep1', ...extra,
  });
  const clips = [
    clip('a1', cameras[0], 10),
    clip('a2', cameras[1], 40, { categories: ['dog'], identities: [{ entity_id: null, name: null, confidence: 0.3, certainty: 'unknown' }], description: null, analysis: 'partial', episode_id: 'ep2' }),
    clip('a3', cameras[0], 90, { media_url: null, thumbnail_url: null, state: 'EVICTED', episode_id: 'ep2' }),
  ];
  return {
    cameras, clips, pause: 'none', corrections: [], notes: [], dismissed: new Set(),
    entities: [{ id: 'e1', kind: 'person', name: 'Alex', aliases: ['Олекса'], samples: 2 }, { id: 'e2', kind: 'pet', name: 'Rex', aliases: [], samples: 1 },
      { id: 'e3', kind: 'visitor', name: 'Visitor 1', aliases: [], samples: 0 }],
    samples: { e1: [{ id: 's1', kind: 'face', asset_id: 'a1', start_ms: 2000, end_ms: 4000, camera_name: 'Front door', time: clips[0].start },
      { id: 's2', kind: 'body', asset_id: 'a1', start_ms: 2000, end_ms: 6000, camera_name: 'Front door', time: clips[0].start }] },
    restrictions: {}, locations: {},
    receipts: [{ id: 'r1', state: 'read', author: 'admin', created_at: at(20), purchased_at: null, note_id: null, items: [
      { name: 'milk', quantity_text: '1', price: '42.90', raw: 'MILK 2.5% 42.90', low_confidence: false },
      { name: 'br3ad', price: '30.00', raw: 'BR3AD 30.00', low_confidence: true }] }],
    chats: [{ id: 'h1', created_at: at(300), turns: [{ at: at(300), question: 'did the dog bark?', answer: {
      session_id: 'h1', mode: 'cloud_routed', intent: 'sounds', language: 'en', statements: [{ text: 'A dog barking was heard in the yard.', origin: 'observed', confidence: 0.6, evidence: [] }],
      coverage: null, unsupported: null, proposal: null } }] }],
    subscriptions: [], preferences: { quiet_from: '22:00', quiet_to: '08:00', muted: [], digest_time: '' },
    cloud: { configured: true, enabled: false, provider: 'api.example.test', model: 'mock-router' }, dispatches: [], reprocess: [], uploads: [],
    review: [{ track_id: 't2', asset_id: 'a2', category: 'dog', start: clips[1].start, camera_name: 'Yard', candidates: [{ entity_id: 'e2', name: 'Rex', confidence: 0.72, certainty: 'possible' }], picture: { x: 0.2, y: 0.2, w: 0.3, h: 0.5 }, group: '', visit: 't2' }],
    subscribers: new Set(),
  };
}
let db = fresh();

const evidence = (c) => ({ asset_id: c.asset_id, start_ms: 3000, end_ms: 5000, camera_name: c.camera_name, time: c.start });
const coverageSummary = () => ({ from: at(1440), to: at(0), cameras: ['Front door', 'Yard'], clips_total: 3, clips_processed: 2, limitations: ['Recordings are motion-triggered; unrecorded activity is not visible.'] });
const coverage = () => [
  { camera_id: 'c1', camera_name: 'Front door', from: at(120), to: at(0), kind: 'enumerated', detail: null },
  { camera_id: 'c2', camera_name: 'Yard', from: at(80), to: at(50), kind: 'gap', detail: 'camera offline' },
];
const detail = (c) => ({
  ...c,
  tracks: [{ id: c.asset_id === 'a2' ? 't2' : 't1', category: c.categories[0], start_ms: 2000, end_ms: 6000, confidence: 0.88, identities: c.identities, revision: 1,
    boxes: [{ t_ms: 2000, x: 0.2, y: 0.2, w: 0.3, h: 0.6 }] }],
  transcripts: c.asset_id === 'a1' ? [{ start_ms: 1000, end_ms: 2000, text: 'hello', language: 'en', speaker: 'S1' }] : [],
  descriptions: c.description ? [{ id: 'd1', language: 'en', text: c.description, origin: 'inferred', model: 'mock-vlm',
    actions: [{ actor_category: 'person', action: 'opens the gate', start_ms: 3000, end_ms: 4000, uncertain: true }] }] : [],
  interactions: c.asset_id === 'a1' ? [{ kind: 'carrying', subject_track_id: 't1', object_track_id: 'gone', start_ms: 2000, end_ms: 4000, confidence: 0.5 }] : [],
  sounds: c.asset_id === 'a1' ? [{ start_ms: 500, end_ms: 1500, label: 'doorbell', confidence: 0.7 }] : [],
  provenance: [{ processor: 'perceive', version: '1', model_rev: 'mock', finished_at: at(5), status: 'SUCCEEDED' }],
});
const episode = (id) => {
  const clips = db.clips.filter((c) => c.episode_id === id);
  return clips.length ? { id, revision: 1, start: clips.at(-1).start, end: clips[0].start, confidence: 0.6,
    cameras: [...new Set(clips.map((c) => c.camera_name))], categories: clips[0].categories, entities: clips[0].identities, clips, note: null } : null;
};

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');
const run = (id, processor, version, status, extra = {}) => ({ run_id: id, processor, version, model_rev: 'mock', status, finished_at: at(status === 'current' ? 5 : 500), categories: {}, transcript: '', description: '', ...extra });
function publish(type, ref) { for (const r of db.subscribers) r.write(`id: ${Date.now()}\ndata: ${JSON.stringify({ type, ref })}\n\n`); }

function api(req, res, url, body) {
  const send = (status, data, headers = {}) => {
    res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...headers });
    res.end(data === undefined ? '' : JSON.stringify(data));
  };
  const fail = (status, code, message) => send(status, { error: { code, message } });
  const p = url.pathname.slice('/api/v1'.length);
  const role = /hm_session=(\w+)/.exec(req.headers.cookie ?? '')?.[1];
  const me = (name) => ({ user: { id: 'u1', name, role: name }, csrf: 'csrf-' + name });

  if (p === '/auth/login') {
    if (!['admin', 'adult'].includes(body.name) || body.password !== 'pw') return fail(401, 'bad_credentials', 'bad credentials');
    return send(200, me(body.name), { 'Set-Cookie': `hm_session=${body.name}; HttpOnly; SameSite=Strict; Path=/` });
  }
  if (!role) return fail(401, 'unauthenticated', 'sign in');
  if (req.method !== 'GET' && req.headers['x-csrf-token'] !== 'csrf-' + role) return fail(403, 'csrf', 'bad csrf token');
  let m;
  const list = (items) => send(200, { items, next_cursor: null });
  if (p === '/auth/me') return send(200, me(role));
  if (p === '/auth/logout') return send(200, {}, { 'Set-Cookie': 'hm_session=; Max-Age=0; Path=/' });
  if (p === '/events') {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' });
    res.write(': ok\n\n'); db.subscribers.add(res);
    res.on('close', () => db.subscribers.delete(res));
    return;
  }
  if (p === '/cameras' && req.method === 'GET') return list(db.cameras);
  if (p === '/cameras') { const c = { id: 'c' + (db.cameras.length + 1), ...body, masks: [], policy: { capture: false, analysis: false, identity: false, audio: false, describe: false, export: false, cloud_text: false } }; db.cameras.push(c); return send(201, c); }
  if ((m = p.match(/^\/cameras\/(\w+)$/))) {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    const c = db.cameras.find((x) => x.id === m[1]); Object.assign(c, body); return send(200, c);
  }
  if (p === '/day') {
    const q = url.searchParams;
    const cameras = [...new Map(db.clips.map((c) => [c.camera_id, { id: c.camera_id, name: c.camera_name }])).values()];
    const clips = db.clips.map((c) => ({ asset_id: c.asset_id, camera_id: c.camera_id, at: Date.parse(c.start), duration_ms: c.duration_ms ?? 10000, thumbnail_url: c.thumbnail_url ?? null,
      who: c.identities.filter((i) => i.entity_id).map((i) => ({ entity_id: i.entity_id, name: i.name, category: 'person', certainty: i.certainty, start_ms: 0, end_ms: 5000 })) })).sort((a, b) => a.at - b.at);
    const date = q.get('date') || new Date(clips.at(-1).at).toISOString().slice(0, 10);
    const from = Date.parse(`${date}T00:00:00Z`);
    return send(200, { date, from, to: from + 86400000, cameras, clips: clips.filter((c) => c.at >= from && c.at < from + 86400000), coverage: [] });
  }
  if (p === '/timeline') {
    const q = url.searchParams;
    const items = db.clips.filter((c) => (!q.get('camera') || c.camera_id === q.get('camera')) && (!q.get('category') || c.categories.includes(q.get('category'))));
    return send(200, { items: items.slice(0, Number(q.get('limit') ?? 50)), next_cursor: null, coverage: coverage() });
  }
  if ((m = p.match(/^\/assets\/(\w+)\/revisions$/))) return list([
    run('run2', 'perceive', '2', 'current', { categories: { person: 2 } }),
    run('run1', 'perceive', '1', 'superseded', { categories: { person: 1 } }),
    run('run3', 'transcribe', '2', 'current', { transcript: 'hello' }),
  ]);
  if ((m = p.match(/^\/assets\/(\w+)(?:\/(\w+))?$/))) {
    const c = db.clips.find((x) => x.asset_id === m[1]);
    if (!c) return fail(404, 'not_found', 'no such clip');
    if (!m[2]) return send(200, detail(c));
    if (m[2] === 'thumbnail') { res.writeHead(200, { 'Content-Type': 'image/svg+xml' }); return res.end('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 9"><rect width="16" height="9" fill="#567"/></svg>'); }
    if (m[2] === 'media') {
      const r = /bytes=(\d+)-(\d*)/.exec(req.headers.range ?? '');
      const start = r ? +r[1] : 0, end = r && r[2] ? +r[2] : video.length - 1;
      res.writeHead(r ? 206 : 200, { 'Content-Type': 'video/webm', 'Accept-Ranges': 'bytes', 'Content-Length': end - start + 1, ...(r ? { 'Content-Range': `bytes ${start}-${end}/${video.length}` } : {}) });
      return res.end(video.subarray(start, end + 1));
    }
    if (m[2] === 'pin') { c.pinned = body.pinned; return send(200, {}); }
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    if (m[2] === 'evict') { c.media_url = null; c.state = 'EVICTED'; publish('asset.updated', c.asset_id); }
    return send(202);
  }
  if (p === '/episodes') return list(['ep1', 'ep2'].map(episode).filter(Boolean));
  if (p === '/episodes/merge') { for (const c of db.clips) if (body.episode_ids.includes(c.episode_id)) c.episode_id = body.episode_ids[0]; return send(200, {}); }
  if ((m = p.match(/^\/episodes\/(\w+)\/split$/))) { const i = db.clips.findIndex((c) => c.asset_id === body.asset_id); db.clips.forEach((c, j) => { if (j <= i && c.episode_id === m[1]) c.episode_id = 'ep3'; }); return send(200, {}); }
  if ((m = p.match(/^\/episodes\/(\w+)$/))) { const e = episode(m[1]); return e ? send(200, e) : fail(404, 'not_found', 'no episode'); }
  if (p === '/entities' && req.method === 'GET') return list(db.entities);
  if (p === '/entities') { const e = { id: 'e' + (db.entities.length + 1), samples: 0, ...body }; db.entities.push(e); return send(201, e); }
  if ((m = p.match(/^\/entities\/(\w+)\/forget$/))) { db.entities = db.entities.filter((e) => e.id !== m[1]); return send(202); }
  if ((m = p.match(/^\/entities\/(\w+)\/samples\/(\w+)$/))) {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    db.samples[m[1]] = (db.samples[m[1]] ?? []).filter((s) => s.id !== m[2]); return send(202, {});
  }
  if ((m = p.match(/^\/entities\/(\w+)\/restrictions$/))) {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    db.restrictions[m[1]] = body; if (body.no_identify) db.samples[m[1]] = []; db.chats = []; return send(202, {});
  }
  if ((m = p.match(/^\/entities\/(\w+)\/promote$/))) {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    const e = db.entities.find((x) => x.id === m[1]); e.kind = 'person'; if (body.name) e.name = body.name; return send(202, {});
  }
  if ((m = p.match(/^\/entities\/(\w+)\/location$/))) {
    (db.locations[m[1]] ??= []).unshift({ location: body.location, time: body.at ?? at(0), author: role }); return send(202, {});
  }
  if ((m = p.match(/^\/entities\/(\w+)$/))) {
    const e = db.entities.find((x) => x.id === m[1]);
    return e ? send(200, { ...e, sightings: [{ asset_id: 'a1', start: db.clips[0].start, camera_name: 'Front door', confidence: 0.72, certainty: 'likely' }],
      sample_list: db.samples[e.id] ?? [], stated_locations: db.locations[e.id] ?? [], restrictions: db.restrictions[e.id] ?? { no_identify: false, no_routines: false } })
      : fail(404, 'not_found', 'forgotten or unknown');
  }
  if (p === '/review') return list(url.searchParams.get('named') === 'auto' ? [] : db.review);
  if (p === '/review/doubts') return list([]);
  if (/^\/tracks\/\w+\/picture$/.test(p)) { res.writeHead(200, { 'Content-Type': 'image/svg+xml' }); return res.end('<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"><rect width="640" height="360" fill="#765"/></svg>'); }
  if (p === '/corrections/batch') { db.corrections.push(body); db.review = body.category && body.category !== 'object' ? db.review.map((r) => (body.track_ids.includes(r.track_id) ? { ...r, category: body.category, candidates: [] } : r)) : db.review.filter((r) => !body.track_ids.includes(r.track_id)); return send(200, {}); }
  if (p === '/corrections') { db.corrections.push(body); db.review = db.review.filter((r) => r.track_id !== body.track_id); return send(201, { id: 'k' + db.corrections.length }); }
  if (p === '/chat/sessions') return list(db.chats.map((c) => ({ id: c.id, created_at: c.created_at, title: c.turns[0].question })));
  if ((m = p.match(/^\/chat\/sessions\/(\w+)$/))) {
    const chat = db.chats.find((c) => c.id === m[1]);
    if (!chat) return fail(404, 'not_found', 'not found');
    if (req.method === 'DELETE') { db.chats = db.chats.filter((c) => c !== chat); return send(202, {}); }
    return list(chat.turns);
  }
  if (p === '/ask') {
    const uk = body.language === 'uk';
    const fix = /actually|насправді/i.test(body.question);
    const supply = /milk|молок/i.test(body.question);
    const sessionId = body.session_id ?? 's' + (db.chats.length + 1);
    const answer = {
      session_id: sessionId, mode: 'deterministic', intent: fix ? 'correction' : 'last_seen', language: body.language ?? 'en',
      statements: fix || supply ? [] : [
        { text: uk ? 'Людину видно біля вхідних дверей.' : 'A person was recorded at the front door.', origin: 'observed', confidence: null, evidence: [evidence(db.clips[0])] },
        { text: uk ? 'Ймовірно, це Alex.' : 'This is likely Alex.', origin: 'inferred', confidence: 0.72, evidence: [evidence(db.clips[0])] },
      ],
      coverage: fix ? null : coverageSummary(), unsupported: supply ? 'supply estimates are not available' : null,
      proposal: fix ? { type: 'identity', track_id: 't2', entity_id: 'e2', description: 'Label the dog in the yard as Rex.' } : null,
    };
    let chat = db.chats.find((c) => c.id === sessionId);
    if (!chat) db.chats.unshift(chat = { id: sessionId, created_at: at(0), turns: [] });
    chat.turns.push({ at: at(0), question: body.question, answer });
    return send(200, answer);
  }
  if (p === '/push/key') return send(200, { enabled: true, public_key: 'BPzJ0mock_public-keyAAAA' });
  if (p === '/push/subscriptions') {
    db.subscriptions = db.subscriptions.filter((e) => e !== body.endpoint);
    if (req.method === 'POST') db.subscriptions.push(body.endpoint);
    return send(202, {});
  }
  if (p === '/notifications') return list([
    { id: 'm1', class: 'insight', kind: 'restock', ref: 'i1', created_at: at(30), title: url.searchParams.get('language') === 'uk' ? 'Можливо, закінчується' : 'Possibly running low' },
    { id: 'm2', class: 'alert', kind: 'disk_warning', ref: 'warning', created_at: at(90), title: 'System needs attention' },
  ]);
  if (p === '/notifications/preferences') { if (req.method === 'PUT') db.preferences = body; return send(200, db.preferences); }
  if (p === '/receipts' && req.method === 'GET') return list(db.receipts);
  if (p === '/receipts') {
    const r = { id: 'r' + (db.receipts.length + 1) + '_' + db.uploads.length, state: 'pending', author: role, created_at: at(0), purchased_at: null, note_id: null, items: [] };
    db.uploads.push({ id: r.id, type: req.headers['content-type'], bytes: body.length }); db.receipts.unshift(r);
    // Reading finishes a little later and is announced, as on the real server.
    setTimeout(() => { r.state = 'read'; r.items = [{ name: 'eggs', raw: 'EGGS 60.00', price: '60.00', low_confidence: false }]; publish('receipt.updated', r.id); }, 400);
    return send(200, { id: r.id });
  }
  if ((m = p.match(/^\/receipts\/(\w+)(?:\/(\w+))?$/))) {
    const r = db.receipts.find((x) => x.id === m[1]);
    if (!r) return fail(404, 'not_found', 'no receipt');
    if (m[2] === 'image') { res.writeHead(200, { 'Content-Type': 'image/png' }); return res.end(PNG); }
    if (m[2] === 'confirm') {
      r.state = 'confirmed'; r.note_id = 'n' + (db.notes.length + 1); r.purchased_at = body.purchased_at ?? r.created_at;
      r.items = body.items.map((i) => ({ ...i, raw: '', low_confidence: false }));
      db.notes.unshift({ id: r.note_id, revision: 1, occurred_at: r.purchased_at, kind: 'receipt', text: '', items: body.items });
      return send(200, { note_id: r.note_id });
    }
    if (req.method === 'DELETE') { db.receipts = db.receipts.filter((x) => x !== r); return send(202, {}); }
  }
  if (p === '/privacy/cloud') {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    db.cloud.enabled = body.enabled;
    if (body.enabled) db.dispatches.unshift({ at: at(0), model: db.cloud.model, sent: 'where is NAME1?' });
    return send(200, { enabled: body.enabled });
  }
  if (p === '/privacy/cloud/dispatches') return role === 'admin' ? list(db.dispatches) : fail(403, 'forbidden', 'admin only');
  if (p === '/transparency') return send(200, {
    cameras: db.cameras.map((c) => ({ ...c, processing: ['probe', 'perceive'] })),
    subjects: db.entities.map((e) => ({ id: e.id, name: e.name, kind: e.kind, samples: e.samples, ...(db.restrictions[e.id] ?? { no_identify: false, no_routines: false }) })),
    retention: { visitor_retention_hours: 72 }, outbound: { push: true, cloud: db.cloud }, backup: { configured: false, include_evidence: false }, local_model_server: true,
  });
  if (p === '/coverage') return list(coverage().filter((c) => !url.searchParams.get('camera') || c.camera_id === url.searchParams.get('camera')));
  if (p === '/processors') return list([{ name: 'perceive', version: '2', model_rev: 'mock', config_hash: 'abcdef0123456789', used: [{ version: '1', model_rev: 'mock', current_results: 0, old_results: 3 }] }]);
  if (p === '/reprocess') {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    db.reprocess.push(body); return send(200, { queued: 3 });
  }
  if (p === '/search') return send(200, { mode: 'lexical', next_cursor: null, items: [{ clip: db.clips[0], snippet: 'walks to the door', source: 'description' }] });
  if (p === '/state') return send(200, { presence: [], last_seen: [{ entity_id: 'e1', name: 'Alex', value: 'Front door', camera_name: 'Front door', location: 'Entrance', observed_at: db.clips[0].start, confidence: 0.7, status: 'stale', basis: 'inferred', evidence: [evidence(db.clips[0])] }] });
  if (p === '/patterns') return list([]);
  if (p === '/insights') return list(db.dismissed.has('i1') ? [] : [{ id: 'i1', kind: 'change', title: 'Later arrivals', body: 'Arrivals were later than usual this week.', confidence: 0.55, created_at: at(60), evidence: [evidence(db.clips[0])] }]);
  if ((m = p.match(/^\/insights\/(\w+)\/dismiss$/))) { db.dismissed.add(m[1]); return send(200, {}); }
  if (p === '/digest/story') { db.storyAsked = true; return send(200, {}); }
  if (p === '/digest') return send(200, { date: url.searchParams.get('date'), story: { paragraphs: db.storyAsked ? [{ part: 'morning', from: at(0), to: at(30), text: 'A quiet morning at home.', evidence: [evidence(db.clips[0])] }] : [], written_at: db.storyAsked ? at(60) : null, clips_described: 2, clips_total: 3, state: 'idle' }, lines: [{ text: '3 recordings from 2 cameras.', origin: 'observed', confidence: null, evidence: [evidence(db.clips[0])] }], coverage: coverageSummary() });
  if (p === '/notes' && req.method === 'GET') return list(db.notes);
  if (p === '/notes') { const n = { id: 'n' + (db.notes.length + 1), revision: 1, occurred_at: at(0), ...body }; db.notes.unshift(n); return send(201, n); }
  if ((m = p.match(/^\/notes\/(\w+)\/revise$/))) { const n = db.notes.find((x) => x.id === m[1]); Object.assign(n, body, { revision: n.revision + 1 }); return send(200, n); }
  if (p === '/supplies') return list(db.notes.flatMap((n) => (n.items ?? []).map((i) => ({ name: i.name, status: n.kind === 'ran_out' ? 'likely_low' : 'likely_available', basis: 'user_said', since: n.occurred_at, note_ids: [n.id], explanation: 'From your note.' }))));
  if (p === '/privacy') return send(200, { pause: db.pause, cameras: db.cameras, cloud: db.cloud, visitor_retention_hours: 72 });
  if (p === '/privacy/pause') { if (role !== 'admin') return fail(403, 'forbidden', 'admin only'); db.pause = body.pause; return send(200, { pause: db.pause }); }
  if (p === '/overview') return send(200, { clips: db.ring?.cameras.some((c) => c.selected) ? 3 : 0, analysed: 3, pending: 0, failed: 0, people: 2, recognised: 1, backup: !!db.backup });
  if (p === '/diagnostics') return list([{ id: 'database', code: 'database.ok', status: 'ok' }, { id: 'jobs', code: 'jobs.failed', status: 'fail', params: { n: 2 }, fix: 'retry' }, { id: 'backup', code: 'backup.off', status: 'warn', fix: '/setup' }]);
  if (p === '/models' && req.method === 'GET') return list([{ role: 'speech', selected: db.speech ?? 'speech-whisper-small', options: [{ name: 'speech-whisper-small', size_mb: 486, installed: true }, { name: 'speech-whisper-turbo', size_mb: 1621, installed: true }] }]);
  if (p === '/models') { db.speech = body.name; return send(200, {}); }
  if (p === '/diagnostics/retry') return send(200, { retried: 2 });
  if (p === '/setup/backup') { db.backup = body.dir; return send(200, { key: 'AGE-SECRET-KEY-SYNTHETIC' }); }
  if (p.startsWith('/ring')) {
    const ring = db.ring ??= { authenticated: false, auto: false, cameras: [{ ref: '123', name: 'Front door', has_subscription: true, selected: false, identity: false }] };
    if (p === '/ring') return send(200, { configured: true, authenticated: ring.authenticated, status: 'ok', syncing: false, auto: ring.auto, disabled: false, blocked: '', last_cycle_at: '', days: ring.days ?? 3, batch: 30, waiting: 0, allowed: ring.cameras.filter((c) => c.selected).map((c) => c.ref), events: {} });
    if (p === '/ring/days') { ring.days = body.days; return send(200, {}); }
    if (p === '/ring/login') { const b = body; if (b.code) ring.authenticated = true; return send(200, { result: b.code ? 'ok' : 'need_code' }); }
    if (p === '/ring/cameras' && req.method === 'GET') return send(200, { items: ring.cameras });
    if (p === '/ring/cameras') { ring.cameras = body.cameras; return send(200, {}); }
    if (p === '/ring/auto') { ring.auto = body.auto; return send(200, {}); }
    return send(200, {});
  }
  if (p === '/system') return send(200, {
    version: 'mock', jobs: [{ processor: 'perceive', state: 'PENDING', count: 2, blocked_reason: 'compute busy', oldest_age_s: 340 }],
    storage: { volumes: [{ name: 'hot', free_bytes: 4e11, total_bytes: 9e11, state: 'ok', days_to_full: 120 }], assets: db.clips.length, bytes: 12e6 },
    adapter: { last_scan_at: null, last_error: 'not configured' }, compute: { coordinator: 'none', status: 'ok' },
    models: [{ role: 'describe', status: 'blocked', model: null, detail: 'no vision preset configured' }],
    alerts: [{ code: 'disk', severity: 'warning', message: 'Disk usage above 80%', since: at(30) }],
  });
  if (p === '/jobs') return list([]);
  return fail(404, 'not_found', 'no such route');
}

export const server = createServer((req, res) => {
  const url = new URL(req.url, 'http://x');
  if (url.pathname === '/__state') { res.writeHead(200, { 'Content-Type': 'application/json' }); res.end(JSON.stringify({ subscriptions: db.subscriptions, preferences: db.preferences, reprocess: db.reprocess, uploads: db.uploads, cameras: db.cameras })); return; }
  if (url.pathname === '/__reset') { for (const r of db.subscribers) r.end(); db = fresh(); res.end('ok'); return; }
  if (url.pathname.startsWith('/api/v1/')) {
    let raw = '';
    req.on('data', (d) => (raw += d));
    req.on('end', () => api(req, res, url, req.headers['content-type']?.startsWith('image/') ? raw : raw ? JSON.parse(raw) : {}));
    return;
  }
  let file = join(root, normalize(url.pathname));
  if (!file.startsWith(root) || !existsSync(file) || !statSync(file).isFile()) file = join(root, 'index.html');
  res.writeHead(200, {
    'Content-Type': TYPES[extname(file)] ?? 'application/octet-stream',
    // The production server should send the same policy; the e2e run proves the app works under it.
    'Content-Security-Policy': "default-src 'self'; img-src 'self' data:; media-src 'self'; style-src 'self'; script-src 'self'; frame-ancestors 'none'",
  });
  res.end(readFileSync(file));
});
server.listen(Number(process.env.PORT ?? 8787), '127.0.0.1');
