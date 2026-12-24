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
    { id: 'c1', slug: 'front', name: 'Front door', location: 'Entrance', timezone: 'Europe/Kyiv', source_provider: 'ring', source_ref: 'r1', policy, masks: [] },
    { id: 'c2', slug: 'yard', name: 'Yard', location: 'Garden', timezone: 'Europe/Kyiv', source_provider: 'manual', source_ref: null, policy: { ...policy, identity: false }, masks: [] },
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
    entities: [{ id: 'e1', kind: 'person', name: 'Alex', aliases: ['Олекса'], samples: 3 }, { id: 'e2', kind: 'pet', name: 'Rex', aliases: [], samples: 1 }],
    review: [{ track_id: 't2', asset_id: 'a2', category: 'dog', start: clips[1].start, camera_name: 'Yard', candidates: [{ entity_id: 'e2', name: 'Rex', confidence: 0.41, certainty: 'possible' }] }],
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
  transcripts: [],
  descriptions: c.description ? [{ id: 'd1', language: 'en', text: c.description, origin: 'inferred', model: 'mock-vlm' }] : [],
  provenance: [{ processor: 'perceive', version: '1', model_rev: 'mock', finished_at: at(5), status: 'SUCCEEDED' }],
});
const episode = (id) => {
  const clips = db.clips.filter((c) => c.episode_id === id);
  return clips.length ? { id, revision: 1, start: clips.at(-1).start, end: clips[0].start, confidence: 0.6,
    cameras: [...new Set(clips.map((c) => c.camera_name))], categories: clips[0].categories, entities: clips[0].identities, clips, note: null } : null;
};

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
    req.on('close', () => db.subscribers.delete(res));
    return;
  }
  if (p === '/cameras' && req.method === 'GET') return list(db.cameras);
  if (p === '/cameras') { const c = { id: 'c' + (db.cameras.length + 1), ...body, masks: [], policy: { capture: false, analysis: false, identity: false, audio: false, describe: false, export: false, cloud_text: false } }; db.cameras.push(c); return send(201, c); }
  if ((m = p.match(/^\/cameras\/(\w+)$/))) {
    if (role !== 'admin') return fail(403, 'forbidden', 'admin only');
    const c = db.cameras.find((x) => x.id === m[1]); Object.assign(c, body); return send(200, c);
  }
  if (p === '/timeline') {
    const q = url.searchParams;
    const items = db.clips.filter((c) => (!q.get('camera') || c.camera_id === q.get('camera')) && (!q.get('category') || c.categories.includes(q.get('category'))));
    return send(200, { items: items.slice(0, Number(q.get('limit') ?? 50)), next_cursor: null, coverage: coverage() });
  }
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
  if ((m = p.match(/^\/entities\/(\w+)$/))) {
    const e = db.entities.find((x) => x.id === m[1]);
    return e ? send(200, { ...e, sightings: [{ asset_id: 'a1', start: db.clips[0].start, camera_name: 'Front door', confidence: 0.72, certainty: 'likely' }] }) : fail(404, 'not_found', 'forgotten or unknown');
  }
  if (p === '/review') return list(db.review);
  if (p === '/corrections') { db.corrections.push(body); db.review = db.review.filter((r) => r.track_id !== body.track_id); return send(201, { id: 'k' + db.corrections.length }); }
  if (p === '/ask') {
    const uk = body.language === 'uk';
    const fix = /actually|насправді/i.test(body.question);
    const supply = /milk|молок/i.test(body.question);
    return send(200, {
      session_id: 's1', mode: 'deterministic', intent: fix ? 'correction' : 'last_seen', language: body.language ?? 'en',
      statements: fix || supply ? [] : [
        { text: uk ? 'Людину видно біля вхідних дверей.' : 'A person was recorded at the front door.', origin: 'observed', confidence: null, evidence: [evidence(db.clips[0])] },
        { text: uk ? 'Ймовірно, це Alex.' : 'This is likely Alex.', origin: 'inferred', confidence: 0.72, evidence: [evidence(db.clips[0])] },
      ],
      coverage: fix ? null : coverageSummary(), unsupported: supply ? 'supply estimates are not available' : null,
      proposal: fix ? { type: 'identity', track_id: 't2', entity_id: 'e2', description: 'Label the dog in the yard as Rex.' } : null,
    });
  }
  if (p === '/search') return send(200, { mode: 'lexical', next_cursor: null, items: [{ clip: db.clips[0], snippet: 'walks to the door', source: 'description' }] });
  if (p === '/state') return send(200, { presence: [], last_seen: [{ entity_id: 'e1', name: 'Alex', value: 'Front door', camera_name: 'Front door', location: 'Entrance', observed_at: db.clips[0].start, confidence: 0.7, status: 'stale', evidence: [evidence(db.clips[0])] }] });
  if (p === '/patterns') return list([]);
  if (p === '/insights') return list(db.dismissed.has('i1') ? [] : [{ id: 'i1', kind: 'change', title: 'Later arrivals', body: 'Arrivals were later than usual this week.', confidence: 0.55, created_at: at(60), evidence: [evidence(db.clips[0])] }]);
  if ((m = p.match(/^\/insights\/(\w+)\/dismiss$/))) { db.dismissed.add(m[1]); return send(200, {}); }
  if (p === '/digest') return send(200, { date: url.searchParams.get('date'), lines: [{ text: '3 recordings from 2 cameras.', origin: 'observed', confidence: null, evidence: [evidence(db.clips[0])] }], coverage: coverageSummary() });
  if (p === '/notes' && req.method === 'GET') return list(db.notes);
  if (p === '/notes') { const n = { id: 'n' + (db.notes.length + 1), revision: 1, occurred_at: at(0), ...body }; db.notes.unshift(n); return send(201, n); }
  if ((m = p.match(/^\/notes\/(\w+)\/revise$/))) { const n = db.notes.find((x) => x.id === m[1]); Object.assign(n, body, { revision: n.revision + 1 }); return send(200, n); }
  if (p === '/supplies') return list(db.notes.flatMap((n) => (n.items ?? []).map((i) => ({ name: i.name, status: n.kind === 'ran_out' ? 'likely_low' : 'likely_available', basis: 'user_said', since: n.occurred_at, note_ids: [n.id], explanation: 'From your note.' }))));
  if (p === '/privacy') return send(200, { pause: db.pause, cameras: db.cameras, cloud: { enabled: false }, visitor_retention_hours: 72 });
  if (p === '/privacy/pause') { if (role !== 'admin') return fail(403, 'forbidden', 'admin only'); db.pause = body.pause; return send(200, { pause: db.pause }); }
  if (p === '/system') return send(200, {
    version: 'mock', jobs: [{ processor: 'perceive', state: 'PENDING', count: 2, blocked_reason: 'compute busy', oldest_age_s: 340 }],
    storage: { volumes: [{ name: 'hot', free_bytes: 4e11, total_bytes: 9e11, state: 'available' }], assets: db.clips.length, bytes: 12e6 },
    adapter: { last_scan_at: null, last_error: 'not configured' }, compute: { coordinator: 'none', status: 'ok' },
    models: [{ role: 'describe', status: 'blocked', model: null, detail: 'no vision preset configured' }],
    alerts: [{ code: 'disk', severity: 'warning', message: 'Disk usage above 80%', since: at(30) }],
  });
  if (p === '/jobs') return list([]);
  return fail(404, 'not_found', 'no such route');
}

export const server = createServer((req, res) => {
  const url = new URL(req.url, 'http://x');
  if (url.pathname === '/__reset') { for (const r of db.subscribers) r.end(); db = fresh(); res.end('ok'); return; }
  if (url.pathname.startsWith('/api/v1/')) {
    let raw = '';
    req.on('data', (d) => (raw += d));
    req.on('end', () => api(req, res, url, raw ? JSON.parse(raw) : {}));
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
