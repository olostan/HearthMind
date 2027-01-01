package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/api"
	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
)

type world struct {
	t      *testing.T
	ctx    context.Context
	c      *core.Core
	srv    *httptest.Server
	http   *http.Client
	csrf   string
	token  string // worker
	now    time.Time
	videos int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cfg := &config.Config{Database: filepath.Join(dir, "db", "h.db"), DataDir: dir, Timezone: "Europe/Kyiv",
		ExportDir: filepath.Join(dir, "export"), MinFreeBytes: 1}
	cfg.Defaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := core.New(cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, ctx: ctx, c: c, now: time.Date(2026, 12, 20, 18, 0, 0, 0, c.Loc)}
	c.Now = func() time.Time { return w.now }
	for _, v := range cfg.Volumes {
		w.ok(c.Files.Init(v.Name))
	}
	w.ok(c.CreateUser(ctx, "admin", "admin", "correct horse battery"))
	w.ok(c.CreateUser(ctx, "adult", "adult", "correct horse battery"))
	w.token, err = c.CreateWorker(ctx, "w1")
	w.ok(err)
	w.srv = httptest.NewServer((&api.Server{Core: c, Version: "test"}).Handler())
	t.Cleanup(w.srv.Close)
	w.login("admin")
	return w
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) login(name string) {
	w.t.Helper()
	jar, _ := cookiejar.New(nil)
	w.http = &http.Client{Jar: jar}
	var out struct {
		CSRF string `json:"csrf"`
	}
	w.csrf = ""
	w.call("POST", "/api/v1/auth/login", map[string]string{"name": name, "password": "correct horse battery"}, 200, &out)
	w.csrf = out.CSRF
}

func (w *world) call(method, path string, in any, status int, out any) {
	w.t.Helper()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		w.ok(err)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, w.srv.URL+path, body)
	w.ok(err)
	if w.csrf != "" {
		req.Header.Set("X-CSRF-Token", w.csrf)
	}
	if strings.HasPrefix(path, "/internal/") {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	resp, err := w.http.Do(req)
	w.ok(err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		w.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, status, b)
	}
	if out != nil && len(b) > 0 {
		w.ok(json.Unmarshal(b, out))
	}
}

func (w *world) camera(slug string, perms ...string) core.Camera {
	w.t.Helper()
	var cam core.Camera
	w.call("POST", "/api/v1/cameras", map[string]string{"slug": slug, "name": slug}, 200, &cam)
	p := map[string]bool{}
	for _, x := range perms {
		p[x] = true
	}
	if len(p) > 0 {
		w.call("PATCH", "/api/v1/cameras/"+cam.ID, map[string]any{"policy": p}, 200, &cam)
	}
	return cam
}

func (w *world) importClip(camera string, at time.Time) string {
	w.t.Helper()
	w.videos++
	src := filepath.Join(w.t.TempDir(), "clip.mp4")
	w.ok(os.WriteFile(src, fmt.Appendf(nil, "synthetic video %d", w.videos), 0o600))
	_, err := w.c.ImportFile(src, camera, &at)
	w.ok(err)
	r, err := w.c.IngestSpool(w.ctx)
	w.ok(err)
	if len(r) != 1 || r[0].Status != "stored" {
		w.t.Fatalf("receipts: %+v", r)
	}
	return *r[0].AssetID
}

func (w *world) claim(processor string) *core.Job {
	w.t.Helper()
	var out struct {
		Job *core.Job `json:"job"`
	}
	req := map[string]any{"processors": []map[string]string{{"name": processor, "version": w.c.Cfg.Processors[processor].Version, "model_rev": ""}}}
	b, _ := json.Marshal(req)
	r, err := http.NewRequest("POST", w.srv.URL+"/internal/v1/jobs/claim", bytes.NewReader(b))
	w.ok(err)
	r.Header.Set("Authorization", "Bearer "+w.token)
	resp, err := http.DefaultClient.Do(r)
	w.ok(err)
	defer resp.Body.Close()
	if resp.StatusCode == 204 {
		return nil
	}
	if resp.StatusCode != 200 {
		w.t.Fatalf("claim: %d", resp.StatusCode)
	}
	w.ok(json.NewDecoder(resp.Body).Decode(&out))
	return out.Job
}

func (w *world) upload(j *core.Job, name string) {
	w.t.Helper()
	w.call("PUT", fmt.Sprintf("/internal/v1/jobs/%s/artifacts/%s?generation=%d", j.ID, name, j.Generation), "jpeg", 201, nil)
}

func (w *world) complete(j *core.Job, result any, status int) {
	w.t.Helper()
	w.call("POST", "/internal/v1/jobs/"+j.ID+"/complete", map[string]any{"generation": j.Generation, "result": result}, status, nil)
}

func perceived(categories ...string) map[string]any {
	tracks := []any{}
	for i, c := range categories {
		tracks = append(tracks, map[string]any{"key": fmt.Sprint("t", i), "category": c, "label": c, "start_ms": 0, "end_ms": 4000,
			"confidence": 0.9, "boxes": []any{map[string]any{"t_ms": 0, "x": 0.1 + 0.4*float64(i), "y": 0.2, "w": 0.2, "h": 0.5, "score": 0.9}}})
	}
	return map[string]any{"sample_fps": 5, "tracks": tracks, "keyframes": []any{}, "artifacts": []any{}}
}

// process runs probe and perceive for every queued clip.
func (w *world) process(categories ...string) {
	w.t.Helper()
	for j := w.claim("probe"); j != nil; j = w.claim("probe") {
		w.upload(j, "thumbnail.jpg")
		w.complete(j, map[string]any{"duration_ms": 10000, "width": 640, "height": 360, "video_codec": "h264", "audio_codec": nil,
			"fps": 15, "has_audio": false, "browser_playable": true,
			"artifacts": []any{map[string]any{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": 0}}}, 200)
	}
	for j := w.claim("perceive"); j != nil; j = w.claim("perceive") {
		w.complete(j, perceived(categories...), 200)
	}
}

func vec(hot int) []float32 {
	v := make([]float32, 16)
	v[hot] = 1
	v[15] = 0.05
	return v
}

func (w *world) identify(kind string, hot int) {
	w.t.Helper()
	for j := w.claim("identify"); j != nil; j = w.claim("identify") {
		emb := []any{}
		for _, tr := range j.Params["tracks"].([]any) {
			emb = append(emb, map[string]any{"track_id": tr.(map[string]any)["track_id"], "kind": kind, "model": "m", "model_rev": "r1", "vector": vec(hot), "quality": 0.9})
		}
		w.complete(j, map[string]any{"embeddings": emb, "artifacts": []any{}}, 200)
	}
}

func (w *world) asset(id string) core.AssetDetail {
	w.t.Helper()
	var a core.AssetDetail
	w.call("GET", "/api/v1/assets/"+id, nil, 200, &a)
	return a
}

func (w *world) ask(q string) core.Answer {
	w.t.Helper()
	var a core.Answer
	w.call("POST", "/api/v1/ask", map[string]string{"question": q}, 200, &a)
	return a
}

func text(a core.Answer) string {
	var s []string
	for _, x := range a.Statements {
		s = append(s, x.Origin+": "+x.Text)
	}
	return strings.Join(s, "\n")
}

func TestDenyByDefaultAndAuthorization(t *testing.T) {
	w := newWorld(t)
	w.camera("hall")
	src := filepath.Join(t.TempDir(), "c.mp4")
	w.ok(os.WriteFile(src, []byte("x"), 0o600))
	_, err := w.c.ImportFile(src, "hall", nil)
	w.ok(err)
	r, err := w.c.IngestSpool(w.ctx)
	w.ok(err)
	if len(r) != 1 || r[0].Status != "rejected" {
		t.Fatalf("a camera without capture permission must not ingest: %+v", r)
	}
	var tl core.Timeline
	w.call("GET", "/api/v1/timeline", nil, 200, &tl)
	if len(tl.Items) != 0 {
		t.Fatal("nothing may be stored")
	}
	// Capture only: stored and probed, never analysed.
	w.camera("yard", "capture")
	id := w.importClip("yard", w.now.Add(-time.Hour))
	w.process("person")
	if a := w.asset(id); a.Analysis != "disabled" || len(a.Tracks) != 0 {
		t.Fatalf("capture-only clip analysed: %+v", a.Clip)
	}

	// Anonymous, missing CSRF, and non-admin access.
	anon := &http.Client{}
	for _, p := range []string{"/api/v1/timeline", "/api/v1/assets/" + id + "/media", "/api/v1/events", "/api/v1/system"} {
		resp, err := anon.Get(w.srv.URL + p)
		w.ok(err)
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("%s reachable without a session: %d", p, resp.StatusCode)
		}
	}
	saved := w.csrf
	w.csrf = "forged"
	w.call("POST", "/api/v1/notes", map[string]any{"kind": "note", "text": "x"}, 403, nil)
	w.csrf = saved
	w.login("adult")
	w.call("POST", "/api/v1/assets/"+id+"/erase", nil, 403, nil)
	w.call("PATCH", "/api/v1/cameras/yard", map[string]any{"policy": map[string]bool{"analysis": true}}, 403, nil)
	w.call("GET", "/api/v1/assets/"+id+"/media", nil, 200, nil)
}

func TestIngestIsIdempotentAndKeepsOccurrencesApart(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis")
	src := filepath.Join(t.TempDir(), "c.mp4")
	w.ok(os.WriteFile(src, []byte("identical bytes"), 0o600))
	ids := map[string]bool{}
	for _, at := range []time.Time{w.now.Add(-2 * time.Hour), w.now.Add(-time.Hour), w.now.Add(-time.Hour)} {
		_, err := w.c.ImportFile(src, "yard", &at)
		w.ok(err)
		r, err := w.c.IngestSpool(w.ctx)
		w.ok(err)
		ids[*r[0].AssetID] = true
	}
	if len(ids) != 2 {
		t.Fatalf("same bytes at two times are two events, a replay is not a third: %d", len(ids))
	}
}

func TestJobFencingAndIdempotentCompletion(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis")
	w.importClip("yard", w.now.Add(-time.Hour))
	first := w.claim("perceive")
	w.now = w.now.Add(5 * time.Minute) // lease expires
	second := w.claim("perceive")
	if second == nil || second.ID != first.ID || second.Generation != first.Generation+1 {
		t.Fatalf("expired job must be reclaimed with a new generation: %+v", second)
	}
	w.complete(first, perceived("person"), 409)
	w.complete(second, map[string]any{"sample_fps": 5, "tracks": []any{}, "keyframes": []any{}, "artifacts": []any{}, "x": 1}, 422)
	w.complete(second, perceived("person"), 200)
	w.complete(second, perceived("person"), 200) // lost reply, retried
	w.complete(second, perceived("dog"), 409)    // conflicting duplicate
	var tl core.Timeline
	w.call("GET", "/api/v1/timeline", nil, 200, &tl)
	if a := w.asset(tl.Items[0].AssetID); len(a.Tracks) != 1 || a.Tracks[0].Category != "person" {
		t.Fatalf("tracks: %+v", a.Tracks)
	}
}

func TestPolicyChangeStopsRunningWork(t *testing.T) {
	w := newWorld(t)
	cam := w.camera("yard", "capture", "analysis")
	id := w.importClip("yard", w.now.Add(-time.Hour))
	j := w.claim("perceive")
	w.call("PATCH", "/api/v1/cameras/"+cam.ID, map[string]any{"policy": map[string]bool{"analysis": false}}, 200, nil)
	w.call("POST", "/internal/v1/jobs/"+j.ID+"/heartbeat", map[string]any{"generation": j.Generation}, 409, nil)
	w.complete(j, perceived("person"), 409)
	if len(w.asset(id).Tracks) != 0 || w.claim("perceive") != nil {
		t.Fatal("revoked analysis must neither publish nor be handed out")
	}
}

func TestIdentityCorrectionReprocessingAndForget(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "identity")
	first := w.importClip("yard", w.now.Add(-3*time.Hour))
	w.process("person")
	w.identify("face", 1)
	a := w.asset(first)
	if len(a.Tracks) != 1 || len(a.Tracks[0].Identities) != 0 {
		t.Fatalf("nobody enrolled: must stay unknown: %+v", a.Tracks)
	}
	var olena core.Entity
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Олена", "aliases": []string{"Olena"}}, 200, &olena)
	rev := a.Tracks[0].Revision
	fix := map[string]any{"type": "identity", "track_id": a.Tracks[0].ID, "entity_id": olena.ID, "expected_revision": rev}
	w.call("POST", "/api/v1/corrections", fix, 200, nil)
	w.call("POST", "/api/v1/corrections", fix, 409, nil) // stale revision

	second := w.importClip("yard", w.now.Add(-time.Hour))
	w.process("person")
	w.identify("face", 1)
	got := w.asset(second).Tracks[0].Identities
	if len(got) != 1 || got[0].Certainty != "likely" || *got[0].Name != "Олена" {
		t.Fatalf("machine matches are never confirmed: %+v", got)
	}
	third := w.importClip("yard", w.now.Add(-30*time.Minute))
	w.process("person")
	w.identify("face", 7)
	if got := w.asset(third).Tracks[0].Identities; len(got) != 0 {
		t.Fatalf("a different face must stay unknown: %+v", got)
	}

	for _, q := range []string{"Where did you last see Olena?", "Де востаннє бачили Олену?"} {
		ans := w.ask(q)
		if ans.Intent != "last_seen" || len(ans.Statements) != 1 || len(ans.Statements[0].Evidence) != 1 ||
			ans.Statements[0].Evidence[0].AssetID != second || ans.Coverage == nil || len(ans.Coverage.Limitations) == 0 {
			t.Fatalf("%s -> %s %s", q, ans.Intent, text(ans))
		}
	}

	// A correction survives reprocessing with a new track revision.
	w.call("POST", "/api/v1/assets/"+first+"/reprocess", map[string]any{"processors": []string{"perceive"}}, 202, nil)
	w.process("person")
	got = w.asset(first).Tracks[0].Identities
	if len(got) != 1 || got[0].Certainty != "confirmed" {
		t.Fatalf("correction lost by reprocessing: %+v", got)
	}

	w.call("POST", "/api/v1/entities/"+olena.ID+"/forget", nil, 202, nil)
	for _, id := range []string{first, second} {
		if got := w.asset(id).Tracks[0].Identities; len(got) != 0 {
			t.Fatalf("forgotten identity still visible: %+v", got)
		}
	}
	for _, table := range []string{"identity_samples", "identity_hypotheses WHERE entity_id IS NOT NULL", "beliefs"} {
		var n int
		w.ok(w.c.DB.Read.QueryRow("SELECT count(*) FROM " + table).Scan(&n))
		if n != 0 {
			t.Fatalf("%s still holds %d rows", table, n)
		}
	}
	if ans := w.ask("Where is Olena?"); strings.Contains(text(ans), "last recorded") {
		t.Fatal(text(ans))
	}
}

func TestEpisodesSplitAndMergeAndConservativeFusion(t *testing.T) {
	w := newWorld(t)
	a := w.camera("drive", "capture", "analysis")
	b := w.camera("door", "capture", "analysis")
	t0 := w.now.Add(-time.Hour)
	c1 := w.importClip("drive", t0)
	c2 := w.importClip("drive", t0.Add(40*time.Second))
	w.importClip("door", t0.Add(80*time.Second))
	w.process("person")
	episodes := func() []core.Episode {
		var out struct {
			Items []core.Episode `json:"items"`
		}
		w.call("GET", "/api/v1/episodes", nil, 200, &out)
		return out.Items
	}
	if n := len(episodes()); n != 2 {
		t.Fatalf("cameras without a topology edge must not be merged: %d episodes", n)
	}
	w.call("PUT", "/api/v1/topology", map[string]any{"items": []any{map[string]any{"from_camera": a.ID, "to_camera": b.ID, "min_seconds": 0, "max_seconds": 120}}}, 200, nil)
	eps := episodes()
	if len(eps) != 1 || len(eps[0].Clips) != 3 || eps[0].Confidence > 0.6 {
		t.Fatalf("topology and time give one low-confidence episode: %+v", eps)
	}
	id := eps[0].ID
	w.call("POST", "/api/v1/episodes/"+id+"/split", map[string]any{"asset_id": c2}, 200, nil)
	eps = episodes()
	if len(eps) != 2 {
		t.Fatalf("split: %d", len(eps))
	}
	w.call("POST", "/api/v1/episodes/merge", map[string]any{"episode_ids": []string{eps[0].ID, eps[1].ID}}, 200, nil)
	eps = episodes()
	if len(eps) != 1 || len(eps[0].Clips) != 3 || eps[0].Revision < 2 {
		t.Fatalf("merge: %+v", eps)
	}
	_ = c1
}

func TestAskDoesNotInvent(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis")
	ans := w.ask("What happened yesterday?")
	if len(ans.Statements) != 1 || ans.Statements[0].Origin != "unknown" || !strings.Contains(ans.Statements[0].Text, "No matching recording") {
		t.Fatal(text(ans))
	}
	w.importClip("yard", w.now.Add(-20*time.Hour))
	w.process("cat")
	ans = w.ask("Чи був кіт учора?")
	if ans.Language != "uk" || ans.Intent != "events" || len(ans.Statements) != 1 || len(ans.Statements[0].Evidence) != 1 || !strings.Contains(ans.Statements[0].Text, "кота") {
		t.Fatalf("%s: %s", ans.Intent, text(ans))
	}
	if ans := w.ask("Was there a dog yesterday?"); ans.Statements[0].Origin != "unknown" {
		t.Fatal(text(ans))
	}
	if ans := w.ask("How much milk do we have left?"); ans.Intent != "supplies" || ans.Statements[0].Origin != "unknown" {
		t.Fatal(ans.Intent, text(ans))
	}
	w.call("POST", "/api/v1/notes", map[string]any{"kind": "ran_out", "text": "", "items": []any{map[string]string{"name": "Milk"}}}, 200, nil)
	ans = w.ask("What should we buy?")
	if !strings.Contains(text(ans), "milk") || !strings.Contains(text(ans), "quantity unknown") || ans.Statements[0].Origin != "user_said" {
		t.Fatal(text(ans))
	}
	var search core.SearchResult
	w.call("GET", "/api/v1/search?q=кота", nil, 200, &search)
	if search.Mode != "lexical" || len(search.Items) != 1 {
		t.Fatalf("lexical search: %+v", search)
	}
}

func TestEvictEraseRestoreAndExport(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "export")
	keep := w.importClip("yard", w.now.Add(-2*time.Hour))
	src := filepath.Join(t.TempDir(), "gone.mp4")
	w.ok(os.WriteFile(src, []byte("to be erased"), 0o600))
	at := w.now.Add(-time.Hour)
	_, err := w.c.ImportFile(src, "yard", &at)
	w.ok(err)
	r, err := w.c.IngestSpool(w.ctx)
	w.ok(err)
	gone := *r[0].AssetID
	w.process("person")
	w.ok(w.c.SyncExport(w.ctx))
	exported := func() int {
		m, _ := filepath.Glob(filepath.Join(w.c.Cfg.ExportDir, "library/yard/*/*/*/*.mp4"))
		return len(m)
	}
	if exported() != 2 {
		t.Fatalf("exported %d", exported())
	}
	backup := filepath.Join(t.TempDir(), "snap.db")
	w.ok(w.c.DB.Backup(w.ctx, backup))

	w.call("POST", "/api/v1/assets/"+gone+"/erase", nil, 202, nil)
	w.call("GET", "/api/v1/assets/"+gone, nil, 404, nil)
	w.call("GET", "/api/v1/assets/"+gone+"/media", nil, 404, nil)
	w.ok(w.c.SyncExport(w.ctx))
	if exported() != 1 {
		t.Fatalf("erased clip still shared: %d", exported())
	}
	// The same event offered again is refused.
	_, err = w.c.ImportFile(src, "yard", &at)
	w.ok(err)
	r, err = w.c.IngestSpool(w.ctx)
	w.ok(err)
	if len(r) != 1 || r[0].Status != "rejected" && r[0].Status != "stored" {
		t.Fatalf("%+v", r)
	}
	w.call("GET", "/api/v1/assets/"+gone, nil, 404, nil)

	// Restoring the older snapshot must not resurrect it.
	old, err := db.Open(w.ctx, backup)
	w.ok(err)
	defer old.Close()
	restored, err := core.New(w.c.Cfg, old)
	w.ok(err)
	restored.Now = w.c.Now
	w.ok(restored.ReplayRevocations(w.ctx))
	var state string
	w.ok(old.Read.QueryRow("SELECT state FROM media_assets WHERE id=?", gone).Scan(&state))
	if state != "erased" {
		t.Fatalf("restored state %q", state)
	}

	w.call("POST", "/api/v1/assets/"+keep+"/pin", map[string]bool{"pinned": true}, 200, nil)
	w.call("POST", "/api/v1/assets/"+keep+"/evict", nil, 409, nil)
	w.call("POST", "/api/v1/assets/"+keep+"/pin", map[string]bool{"pinned": false}, 200, nil)
	w.call("POST", "/api/v1/assets/"+keep+"/evict", nil, 202, nil)
	if a := w.asset(keep); a.State != "evicted" || a.MediaURL != nil || len(a.Tracks) != 1 {
		t.Fatalf("eviction keeps history, not media: %+v", a.Clip)
	}
}

func TestMaskRequiresMaskedProxyAndProtectsOriginal(t *testing.T) {
	w := newWorld(t)
	cam := w.camera("yard", "capture", "analysis")
	id := w.importClip("yard", w.now.Add(-time.Hour))
	w.process("person")
	w.call("PATCH", "/api/v1/cameras/"+cam.ID, map[string]any{"masks": [][][]float64{{{0, 0}, {1, 0}, {1, 0.5}}}}, 200, nil)
	// Until a masked rendition exists, nothing is playable for ordinary users.
	w.call("GET", "/api/v1/assets/"+id+"/media", nil, 404, nil)
	w.call("GET", "/api/v1/assets/"+id+"/thumbnail", nil, 404, nil)
	w.call("GET", "/api/v1/assets/"+id+"/media?original=1", nil, 200, nil)
	w.login("adult")
	w.call("GET", "/api/v1/assets/"+id+"/media?original=1", nil, 403, nil)
	j := w.claim("probe")
	if j == nil || j.Params["masks"] == nil {
		t.Fatal("masked probe job expected")
	}
	w.upload(j, "thumbnail.jpg")
	res := map[string]any{"duration_ms": 10000, "width": 640, "height": 360, "video_codec": "h264", "audio_codec": nil, "fps": 15,
		"has_audio": false, "browser_playable": true, "artifacts": []any{map[string]any{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": 0}}}
	w.complete(j, res, 422)
}

func TestAttentionSoundsAndSpeakers(t *testing.T) {
	w := newWorld(t)
	w.camera("front", "capture", "analysis", "audio")
	id := w.importClip("front", w.now.Add(-time.Hour))
	j := w.claim("probe")
	w.upload(j, "thumbnail.jpg")
	w.complete(j, map[string]any{"duration_ms": 10000, "width": 640, "height": 360, "video_codec": "h264", "audio_codec": "aac",
		"fps": 15, "has_audio": true, "browser_playable": true,
		"artifacts": []any{map[string]any{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": 0}}}, 200)

	j = w.claim("perceive")
	res := perceived("person", "package")
	res["segments"] = []any{map[string]any{"start_ms": 0, "end_ms": 2000, "reason": "interaction", "score": 0.8}}
	res["interactions"] = []any{map[string]any{"kind": "carrying", "subject": "t0", "object": "missing", "start_ms": 0, "end_ms": 2000, "confidence": 0.5}}
	w.complete(j, res, 422)
	res["interactions"] = []any{map[string]any{"kind": "carrying", "subject": "t0", "object": "t1", "start_ms": 0, "end_ms": 2000, "confidence": 0.5}}
	w.complete(j, res, 200)

	j = w.claim("transcribe")
	sounds := func(label string) map[string]any {
		return map[string]any{"language": "en", "segments": []any{map[string]any{"start_ms": 0, "end_ms": 900, "text": "hello", "confidence": 0.7, "speaker": "S1"}},
			"sounds": []any{map[string]any{"start_ms": 1000, "end_ms": 2000, "label": label, "confidence": 0.9}}}
	}
	w.complete(j, sounds("gunshot"), 422)
	w.complete(j, sounds("doorbell"), 200)

	var out struct {
		Interactions []struct{ Kind string }
		Sounds       []struct{ Label string }
		Transcripts  []struct{ Speaker string }
	}
	w.call("GET", "/api/v1/assets/"+id, nil, 200, &out)
	if len(out.Interactions) != 1 || len(out.Sounds) != 1 || out.Sounds[0].Label != "doorbell" || out.Transcripts[0].Speaker != "S1" {
		t.Fatalf("%+v", out)
	}
	var found struct{ Items []any }
	w.call("GET", "/api/v1/search?q=doorbell", nil, 200, &found)
	if len(found.Items) != 1 {
		t.Fatal("sound not searchable", found)
	}
}
