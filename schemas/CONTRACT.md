# Release 1 wire contracts

Status: implementation of the *Proposed* Release 1 profile. Shared by `hearthd` (Go),
the Python adapter/workers and the web app. A semantic change bumps the `schema` or
processor version. JSON is UTF-8, times are RFC 3339 with offset, unknown is `null`.

## 1. Spool (source adapter → core)

```
<spool>/staging/<bundle_id>/          adapter writes here
<spool>/ready/<bundle_id>/media.mp4   published by ONE rename of the directory
                          meta.json
<spool>/receipts/<bundle_id>.json     written atomically by core after durable commit
<spool>/scans/<name>.json             enumeration reports, consumed and removed by core
<spool>/rejected/<bundle_id>/         core moves invalid or unauthorized bundles here
```
Staging and ready are on one filesystem. Writers fsync files and both directories.
`bundle_id` matches `[A-Za-z0-9_-]{1,100}` and is stable for one provider event.
The core removes a ready bundle after writing its receipt. A repeated bundle is harmless.

`meta.json`:
```json
{"schema":1,"bundle_id":"ring-…","provider":"ring","namespace":"opaque-install-id",
 "camera_ref":"provider camera id or camera slug","event_id":"…or null",
 "event_kind":"motion|ding|on_demand|manual|unknown",
 "source_time":"original provider string or null","start":"RFC3339 or null",
 "time_basis":"provider|container|file_mtime|operator|unknown","time_uncertainty_ms":null,
 "duration_ms":null,"media_file":"media.mp4","sha256":"hex","size":123,
 "downloaded_at":"RFC3339","extra":{}}
```
`receipts/<bundle_id>.json`:
`{"schema":1,"bundle_id":"…","status":"stored|duplicate|rejected","asset_id":"… or null","sha256":"…","reason":null,"at":"…"}`

Scan report:
```json
{"schema":1,"provider":"ring","namespace":"…","camera_ref":"…","scanned_at":"…",
 "window_from":"…","window_to":"…","completed":true,"error":null,
 "events":[{"event_id":"…","start":"…","kind":"motion",
            "state":"acknowledged|ready|pending|failed|unavailable|skipped"}]}
```
`completed:false` with `error` means enumeration was not finished; it proves nothing about the window.

## 2. Worker job protocol

`Authorization: Bearer <worker token>` on `/internal/v1/*`.

| Call | Body | Reply |
|---|---|---|
| `POST /internal/v1/jobs/claim` | `{"processors":[{"name":"probe","version":"1","model_rev":""}]}` | `200 {"job":Job}` or `204` |
| `GET  /internal/v1/jobs/{id}/input/media?generation=N` | | media bytes |
| `GET  /internal/v1/jobs/{id}/input/{artifact_id}?generation=N` | | artifact bytes |
| `PUT  /internal/v1/jobs/{id}/artifacts/{name}?generation=N` | bytes | `201 {"sha256":"…"}` |
| `POST /internal/v1/jobs/{id}/heartbeat` | `{"generation":N}` | `200 {"lease_seconds":60}`; `409` = stop, discard |
| `POST /internal/v1/jobs/{id}/complete` | `{"generation":N,"result":{…}}` | `200`; `409` stale; `422` invalid |
| `POST /internal/v1/jobs/{id}/fail` | `{"generation":N,"class":"transient\|resource\|bad_input\|bug","message":"no household content"}` | `200` |
| `POST /internal/v1/jobs/{id}/release` | `{"generation":N,"reason":"compute busy"}` | `200`; back to PENDING, no attempt consumed |

`Job`:
```json
{"id":"uuid","generation":1,"processor":"perceive","version":"1","model_rev":"…",
 "asset_id":"uuid","lease_seconds":60,
 "params":{"masks":[[[0.1,0.1],[0.4,0.1],[0.4,0.5]]]},
 "inputs":[{"id":"artifact uuid","kind":"keyframe","t_ms":1200}]}
```
`probe` jobs also carry `params.audio` (boolean, the camera audio permission).
`masks` are polygons in normalized image coordinates. A worker MUST black them out
before any inference and in every artifact it uploads. `name` matches
`[A-Za-z0-9_.-]{1,80}`.

The idempotency key is `processor@version : asset_id : config_hash : model_rev : generation_of_reprocessing`,
built by the core. A worker advertises the `model_rev` it actually loaded and only
receives jobs for that revision.

## 3. Processor results

`probe@1` — artifacts `thumbnail.jpg`, `proxy.mp4` (when the source is not browser-playable, and ALWAYS when `params.masks` is non-empty):
```json
{"duration_ms":12000,"width":1920,"height":1080,"video_codec":"h264","audio_codec":"aac",
 "fps":15.0,"has_audio":true,"browser_playable":true,
 "artifacts":[{"name":"thumbnail.jpg","kind":"thumbnail","t_ms":6000}]}
```
`perceive@3` (masks in params):
```json
{"sample_fps":5.0,
 "tracks":[{"key":"t1","category":"person|cat|dog|bird|car|truck|bicycle|motorcycle|package|object",
            "label":"raw model class","start_ms":0,"end_ms":4200,"confidence":0.91,
            "boxes":[{"t_ms":0,"x":0.1,"y":0.2,"w":0.2,"h":0.5,"score":0.9}]}],
 "keyframes":[{"name":"kf_001200.jpg","t_ms":1200,"reason":"track_start|track_end|change|interval"}],
 "artifacts":[{"name":"kf_001200.jpg","kind":"keyframe","t_ms":1200}],
 "segments":[{"start_ms":800,"end_ms":2400,"reason":"track_change|interaction|ambiguity|motion","score":0.7}],
 "interactions":[{"kind":"carrying|near","subject":"t1","object":"t2","start_ms":900,"end_ms":2000,"confidence":0.6}]}
```
`segments` are attention windows worth a closer look (at most 32). `interactions` are geometric
relations between tracks of this result (at most 128); they are hypotheses, never actions.
Keyframes are drawn from the attention windows first.

`transcribe@4` (only when audio policy allows; `language` is per segment, the top-level one is the most spoken):
```json
{"language":"uk|en|null",
 "segments":[{"start_ms":0,"end_ms":900,"text":"…","confidence":0.6,"speaker":"S1|null","language":"uk|en"}],
 "sounds":[{"start_ms":0,"end_ms":2000,"label":"dog_bark","confidence":0.7}]}
```
`speaker` labels are local to one clip and never identify anyone. `label` is one of
`dog_bark cat_meow doorbell knock glass_break alarm baby_cry vehicle door footsteps water`.

`identify@1` — `params.tracks:[{"track_id":"uuid","category":"person","boxes":[…]}]`; the worker
returns embeddings only and never sees the gallery. Matching happens in the core.
```json
{"embeddings":[{"track_id":"uuid","kind":"face|body|pet","model":"…","model_rev":"…",
                "vector":[0.1],"quality":0.8}],
 "artifacts":[]}
```
`describe@6` (told the names of confidently recognised boxes, stored as track
references; claimed only after `identify`) runs inside `hearthd`, with a second verification pass over claimed actions, through the model gateway; no worker claims it. People and pets are outlined and numbered on the frames. Stored text refers to their tracks (`{{t:ID}}`), never to names; names are filled in when the text is read, and search indexes keep none.

## 4. Embedding service

OpenAI-compatible `POST /v1/embeddings {"input":["…"],"model":"…"}` →
`{"model":"exact id","data":[{"index":0,"embedding":[…]}]}` on loopback only.

`POST /v1/ocr` (same loopback service) takes raw `image/jpeg` or `image/png` bytes (≤ 20 MB) and returns
`{"model":"exact id","width":1000,"height":2000,"lines":[{"text":"МОЛОКО 2,5% 42.90","confidence":0.93,"box":[0.1,0.2,0.6,0.03]}]}`
with lines in reading order and `box` as normalized `[x,y,w,h]`. Ukrainian and English.

`hm-models revs` prints `name<TAB>model_rev<TAB>processor_version` per processor, then `embed`, then `ocr` (those two rows have two columns; `probe` has an empty `model_rev`).

## 5. Public API (`/api/v1`)

Cookie session `hm_session` (HttpOnly, SameSite=Strict). Every non-GET request
except login sends `X-CSRF-Token`. Errors: `{"error":{"code":"…","message":"…"}}`.
Lists are `{"items":[…],"next_cursor":null|"…"}`. Roles: `admin`, `adult`; (A) = admin only.

| Method and path | Request → response |
|---|---|
| `POST /auth/login` | `{name,password}` → `{user:{id,name,role},csrf}` |
| `POST /auth/logout`, `GET /auth/me` | me → same shape as login |
| `GET /cameras` | `{items:[Camera]}` |
| `POST /cameras` (A) | `{slug,name,location,timezone,source_provider,source_ref}` → Camera |
| `PATCH /cameras/{id}` (A) | any of name, location, `policy{capture,analysis,identity,audio,describe,export,cloud_text}`, `masks` → Camera |
| `GET /timeline?from&to&camera&category&entity&cursor&limit` | `{items:[Clip],next_cursor,coverage:[Coverage]}` newest first |
| `GET /assets/{id}` | Clip plus `{tracks:[Track],transcripts:[{start_ms,end_ms,text,language}],descriptions:[{id,language,text,origin:"inferred",model}],provenance:[{processor,version,model_rev,finished_at,status}]}` |
| `GET /assets/{id}/media`, `/assets/{id}/thumbnail` | bytes (range supported) |
| `POST /assets/{id}/pin` | `{pinned}` |
| `POST /assets/{id}/evict` (A), `/erase` (A) | 202 |
| `POST /assets/{id}/reprocess` (A) | `{processors:["perceive"]}` → 202 |
| `GET /episodes?from&to&cursor`, `GET /episodes/{id}` | `{id,revision,start,end,confidence,cameras:[name],categories:[…],entities:[IdentityRef],clips:[Clip],note}` |
| `GET /entities` | `{items:[Entity]}` |
| `POST /entities` | `{kind:"person"\|"pet"\|"visitor",name,aliases:[…]}` → Entity |
| `GET /entities/{id}` | Entity plus `{sightings:[{asset_id,start,camera_name,confidence,certainty}]}` |
| `POST /entities/{id}/forget` (A) | 202 |
| `GET /day?date=` | one home-time day: `{date,from,to,cameras,clips:[{asset_id,camera_id,at,duration_ms,thumbnail_url,who}],coverage}`; times are epoch ms, `who` times are within the clip |
| `GET /review/doubts` | `{items:[ReviewItem + labelled]}`: confirmed sightings worth a second look |
| `GET /review` | `{items:[{track_id,asset_id,category,start,camera_name,candidates:[IdentityRef]}],automatic}`; `?named=auto` lists the `automatic` ones |
| `POST /corrections` | `{type:"identity"\|"category"\|"reject_identity",track_id,entity_id:null\|uuid,category?,expected_revision?}` → `{id}` |
| `POST /episodes/{id}/split` | `{asset_id}` (that clip and later ones form a new episode); `POST /episodes/merge {episode_ids:[…]}` |
| `POST /ask` | `{question,language?:"en"\|"uk",session_id?}` → Answer |
| `GET /search?q=&from&to` | `{items:[{clip:Clip,snippet,source:"description"\|"transcript"\|"label"\|"note"}],mode:"hybrid"\|"lexical"}` |
| `GET /state` | `{presence:[Belief],last_seen:[Belief]}` |
| `GET /patterns` | `{items:[{id,kind,subject,method,window_days,n,eligible_days,result,computed_at}]}` |
| `GET /insights`, `POST /insights/{id}/dismiss` | `{items:[{id,kind,title,body,confidence,created_at,evidence:[Evidence]}]}` |
| `GET /digest?date=YYYY-MM-DD&language=` | `{date,lines:[Statement],coverage:CoverageSummary}` |
| `GET /notes`, `POST /notes` | `{kind:"note"\|"bought"\|"ran_out"\|"receipt",text,occurred_at?,items?:[{name,quantity_text?}]}` |
| `POST /notes/{id}/revise` | `{text,items?}` → new revision |
| `GET /supplies` | `{items:[{name,status:"likely_available"\|"likely_low"\|"unknown",basis:"user_said"\|"inferred"\|"unknown",since,note_ids:[…],explanation}]}` |
| `GET /privacy` | `{pause:"none"\|"ingest"\|"analysis",cameras:[Camera],cloud:{configured,enabled,provider,model},visitor_retention_hours}` |
| `PUT /privacy/pause` (A) | `{pause}` |
| `GET /system` | `{version,jobs:[{processor,state,count,blocked_reason,oldest_age_s}],storage:{volumes:[{name,free_bytes,total_bytes,state}],assets,bytes},adapter:{last_scan_at,last_error},compute:{coordinator,status},models:[{role,status,model,detail}],alerts:[{code,severity,message,since}]}` |
| `GET /jobs?state=`, `POST /jobs/{id}/retry` (A) | job rows |
| `GET /events` | SSE; `id:` cursor, `data:{"type":"asset.created\|asset.updated\|episode.updated\|insight.created\|system.alert","ref":"uuid"}`; `resync` event = refetch |
| `GET /healthz`, `/readyz` | 200/503 |

```
Camera      {id,slug,name,location,timezone,source_provider,source_ref,policy:{…7 booleans},masks}
Clip        {asset_id,camera_id,camera_name,start:null|time,time_basis,duration_ms,state,
             analysis:"none"|"pending"|"partial"|"done"|"disabled",pinned,thumbnail_url:null|str,
             media_url:null|str,categories:[str],identities:[IdentityRef],description:null|str,episode_id:null|uuid}
IdentityRef {entity_id:null|uuid,name:null|str,confidence:0..1,certainty:"confirmed"|"likely"|"possible"|"unknown"}
Track       {id,category,start_ms,end_ms,confidence,identities:[IdentityRef],revision,boxes:[…]}
Asset       Clip + {tracks:[Track],transcripts:[{start_ms,end_ms,text,language,speaker:null|"S1"}],
             descriptions:[{id,language,text,origin,model,actions:[{actor_category,action,start_ms,end_ms,uncertain}]}],
             provenance:[{processor,version,model_rev,finished_at,status}],
             interactions:[{kind,subject_track_id,object_track_id,start_ms,end_ms,confidence}],
             sounds:[{start_ms,end_ms,label,confidence}]}
Entity      {id,kind,name,aliases:[…],samples:int}
Coverage    {camera_id,camera_name,from,to,kind:"enumerated"|"gap"|"unavailable"|"disabled"|"paused"|"unprocessed",detail}
Evidence    {asset_id,start_ms,end_ms,camera_name,time}
Statement   {text,origin:"observed"|"inferred"|"user_said"|"unknown",confidence:null|number,evidence:[Evidence],note_ids:[…]}
CoverageSummary {from,to,cameras:[name],clips_total,clips_processed,limitations:[str]}
Belief      {entity_id,name,value,camera_name:null|str,location,observed_at,confidence,status:"current"|"stale"|"unknown",
             basis:"observed"|"inferred"|"user_said"|"unknown",evidence:[Evidence]}
Answer      {session_id,mode:"deterministic"|"llm_routed"|"cloud_routed",intent,language,statements:[Statement],
             coverage:CoverageSummary|null,unsupported:null|str,
             proposal:null|{type,track_id,entity_id,description}}
```

### Notifications, retention and storage
- `GET /push/key` → `{enabled,public_key}`; `POST|DELETE /push/subscriptions` `{endpoint}` → 202. Pushes carry no payload.
- `GET /notifications` → `{items:[{id,class:"insight"|"alert"|"digest",kind,ref,created_at,title}]}`
- `GET|PUT /notifications/preferences` `{quiet_from:"HH:MM",quiet_to:"HH:MM",muted:["restock"|"routine_missing"|"unused_supply"],digest_time:"HH:MM"|""}`
- `Camera.retain_days` (0 = keep forever), settable by `PATCH /cameras/{id}` (A).
- `GET /system` volumes carry `days_to_full` (number or null).

### Receipts
- `POST /receipts` raw JPEG/PNG body (≤ 10 MB) → `{id}`; `GET /receipts` → `{items:[{id,state:"pending"|"read"|"confirmed"|"failed",items:[{name,quantity_text,price,raw,low_confidence}],purchased_at,author,created_at,note_id}]}`
- `GET /receipts/{id}/image`; `POST /receipts/{id}/confirm` `{items:[{name,quantity_text?}],purchased_at?}` → `{note_id}`; `DELETE /receipts/{id}` → 202.
- SSE type `receipt.updated`. Insight kind `unused_supply`.

### Conversations and the optional cloud router
- `intent` is one of `last_seen|presence|events|count|supplies|routine|coverage|search|sounds|changes|explain|correction|unsupported`. The core writes every statement.
- `GET /chat/sessions` → `{items:[{id,created_at,title}]}`; `GET /chat/sessions/{id}` → `{items:[{at,question,answer:Answer}]}`; `DELETE /chat/sessions/{id}` → 202. Own sessions only.
- All history is dropped when anything is erased, forgotten or restricted.
- `PUT /privacy/cloud` (A) `{enabled}` → CloudStatus (422 when no provider is configured); `GET /privacy/cloud/dispatches` (A) → `{items:[{at,model,sent}]}`.

### Household records, restrictions and transparency
- `GET /entities/{id}` → Entity plus `sightings:[{asset_id,start,camera_name,confidence,certainty}]`, `sample_list:[{id,kind,asset_id,start_ms,end_ms,camera_name,time}]`, `stated_locations:[{location,time,author}]`, `restrictions:{no_identify,no_routines}`.
- `DELETE /entities/{id}/samples/{sample}` (A) → 202.
- `PUT /entities/{id}/restrictions` (A) `{no_identify,no_routines}` → 202. `no_identify` deletes samples and automatic suggestions for that subject; labels a person set stay.
- `POST /entities/{id}/promote` (A) `{name?}` → 202 (visitor → person).
- `POST /entities/{id}/location` `{location,at?}` → 202. Shown as `user_said` in `/state` until a later sighting.
- `GET /coverage?from&to&camera` → `{items:[Coverage]}` (default: last 24 h).
- `GET /transparency` → `{cameras:[Camera+{processing:[processor]}],subjects:[{id,name,kind,samples,no_identify,no_routines}],retention:{visitor_retention_hours},outbound:{push,cloud:CloudStatus},backup:{configured,include_evidence},local_model_server}`.

### Reprocessing, registry and metrics
- `GET /assets/{id}/revisions` → `{items:[{run_id,processor,version,model_rev,status:"current"|"superseded"|"invalidated",finished_at,categories,transcript,description}]}`.
- `POST /reprocess` (A) `{processors:[…],camera?,from?,to?,below_confidence?,limit?≤500}` → `{queued}`.
- `GET /processors` → `{items:[{name,version,model_rev,config_hash,used:[{version,model_rev,current_results,old_results}]}]}`.
- `/metrics` (loopback only) uses fixed label vocabularies, never names.

### Additions
- `GET /auth/me` and `POST /auth/login` also return `timezone` (household).
- `?language=en|uk` applies to every endpoint that returns server-written text.
- `GET /jobs` items: `{id,processor,state,asset_id,attempts,blocked_reason,last_error}`.
- `GET /notes` items: `{id,logical_id,revision,kind,text,items,occurred_at,author}`.
- `GET|PUT /topology` (PUT admin): `{items:[{from_camera,to_camera,min_seconds,max_seconds}]}`.
- `GET /assets/{id}/media?original=1` (admin) returns the unmasked original of a masked camera.
- SSE sends `event: resync` with `data: {"type":"resync"}` when the cursor is too old.

`story/1` is produced inside `hearthd` from current English clip descriptions of
one local day: it is idempotent on a fingerprint of that text, stores clip ids
per paragraph, and never changes descriptions or evidence (ADR-0010).
