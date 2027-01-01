package core

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var artifactName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,79}$`)

// Categories is the closed vocabulary a detector may emit.
var Categories = []string{"person", "cat", "dog", "bird", "car", "truck", "bicycle", "motorcycle", "package", "object"}

type Artifact struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	TMS  int64  `json:"t_ms"`
}

type Box struct {
	TMS   int64   `json:"t_ms"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Score float64 `json:"score"`
}

type ProbeResult struct {
	DurationMS      int64      `json:"duration_ms"`
	Width           int        `json:"width"`
	Height          int        `json:"height"`
	VideoCodec      string     `json:"video_codec"`
	AudioCodec      *string    `json:"audio_codec"`
	FPS             float64    `json:"fps"`
	HasAudio        bool       `json:"has_audio"`
	BrowserPlayable bool       `json:"browser_playable"`
	Artifacts       []Artifact `json:"artifacts"`
}

type TrackResult struct {
	Key        string  `json:"key"`
	Category   string  `json:"category"`
	Label      string  `json:"label"`
	StartMS    int64   `json:"start_ms"`
	EndMS      int64   `json:"end_ms"`
	Confidence float64 `json:"confidence"`
	Boxes      []Box   `json:"boxes"`
}

type PerceiveResult struct {
	SampleFPS float64       `json:"sample_fps"`
	Tracks    []TrackResult `json:"tracks"`
	Keyframes []struct {
		Name   string `json:"name"`
		TMS    int64  `json:"t_ms"`
		Reason string `json:"reason"`
	} `json:"keyframes"`
	Artifacts    []Artifact    `json:"artifacts"`
	Segments     []Segment     `json:"segments"`
	Interactions []Interaction `json:"interactions"`
}

type TranscribeResult struct {
	Language *string `json:"language"`
	Segments []struct {
		StartMS    int64    `json:"start_ms"`
		EndMS      int64    `json:"end_ms"`
		Text       string   `json:"text"`
		Confidence *float64 `json:"confidence"`
		Speaker    *string  `json:"speaker"`
		// Language of this stretch; a clip may switch.
		Language *string `json:"language"`
	} `json:"segments"`
	Sounds []Sound `json:"sounds"`
}

type IdentifyResult struct {
	Embeddings []struct {
		TrackID  string    `json:"track_id"`
		Kind     string    `json:"kind"`
		Model    string    `json:"model"`
		ModelRev string    `json:"model_rev"`
		Vector   []float32 `json:"vector"`
		Quality  float64   `json:"quality"`
	} `json:"embeddings"`
	Artifacts []Artifact `json:"artifacts"`
}

type Action struct {
	ActorCategory string `json:"actor_category"`
	Action        string `json:"action"`
	StartMS       int64  `json:"start_ms"`
	EndMS         int64  `json:"end_ms"`
	Uncertain     bool   `json:"uncertain"`
}

type DescribeResult struct {
	DescriptionEN string   `json:"description_en"`
	DescriptionUK string   `json:"description_uk"`
	Actions       []Action `json:"actions"`
}

func decodeStrict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return invalid("result does not match the processor schema: %v", err)
	}
	return nil
}

func (c *Core) stagingDir(job string, gen int64) string {
	return filepath.Join(c.Cfg.DataDir, "staging", fmt.Sprintf("%s-%d", job, gen))
}

// PutArtifact stores a worker's file in its attempt-scoped staging directory.
func (c *Core) PutArtifact(ctx context.Context, worker, id string, gen int64, name string, r io.Reader) (string, error) {
	if !artifactName.MatchString(name) {
		return "", invalid("bad artifact name")
	}
	if _, _, err := c.live(ctx, c.DB.Read, worker, id, gen); err != nil {
		return "", err
	}
	dir := c.stagingDir(id, gen)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	const limit = 512 << 20
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", invalid("artifact too large")
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// OpenInput returns the media (artifactID == "media") or one listed artifact of
// a job the worker currently holds.
func (c *Core) OpenInput(ctx context.Context, worker, id string, gen int64, artifactID string) (*os.File, error) {
	l, _, err := c.live(ctx, c.DB.Read, worker, id, gen)
	if err != nil {
		return nil, err
	}
	var vol, key string
	if artifactID == "media" {
		err = c.DB.Read.QueryRowContext(ctx, "SELECT volume,rel_key FROM media_assets WHERE id=? AND state='available'", l.assetID).Scan(&vol, &key)
	} else {
		err = c.DB.Read.QueryRowContext(ctx, "SELECT volume,rel_key FROM derived_files WHERE id=? AND asset_id=?", artifactID, l.assetID).Scan(&vol, &key)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return c.Files.Open(vol, key)
}

type published struct {
	Artifact
	id, key, sha string
}

// Complete validates a result and, in one transaction, stores it with its
// provenance, finishes the job and queues what follows. Repeating an accepted
// completion succeeds without duplicating anything.
func (c *Core) Complete(ctx context.Context, worker, id string, gen int64, raw json.RawMessage, promptRev, model string) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return invalid("result is not JSON")
	}
	sum := sha256.Sum256(compact.Bytes())
	digest := hex.EncodeToString(sum[:])
	accepted := func(l leased) bool {
		return l.state == "SUCCEEDED" && l.generation == gen && l.owner.String == worker && l.result.String == digest
	}
	l, err := jobRow(ctx, c.DB.Read, id)
	if err != nil {
		return err
	}
	if accepted(l) {
		return nil
	}
	l, cam, err := c.live(ctx, c.DB.Read, worker, id, gen)
	if err != nil {
		return err
	}
	res, arts, err := parseResult(l.processor, raw, cam)
	if err != nil {
		return err
	}
	volume := c.Cfg.Volumes[0].Name
	var files []published
	for _, a := range arts {
		f, err := os.Open(filepath.Join(c.stagingDir(id, gen), a.Name))
		if err != nil {
			return invalid("listed artifact %q was not uploaded", a.Name)
		}
		key := fmt.Sprintf("derived/%s/%s-%d/%s", l.assetID, id, gen, a.Name)
		sha, _, err := c.Files.Put(volume, key, f, "")
		f.Close()
		if err != nil {
			return err
		}
		files = append(files, published{Artifact: a, id: NewID(), key: key, sha: sha})
	}
	err = c.tx(ctx, func(t *sql.Tx) error {
		cur, err := jobRow(ctx, t, id)
		if err != nil {
			return err
		}
		if accepted(cur) {
			return nil
		}
		l, cam, err := c.live(ctx, t, worker, id, gen)
		if err != nil {
			return err
		}
		runID := NewID()
		if err := exec(ctx, t, "UPDATE processor_runs SET status='superseded' WHERE asset_id=? AND processor=? AND status='current'", l.assetID, l.processor); err != nil {
			return err
		}
		if err := exec(ctx, t, `INSERT INTO processor_runs(id,job_id,asset_id,processor,version,model_rev,prompt_rev,config_hash,policy_version,worker,finished_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, runID, id, l.assetID, l.processor, l.version, l.modelRev, promptRev, l.config, l.policy, worker, c.now()); err != nil {
			return err
		}
		for _, f := range files {
			if err := exec(ctx, t, "INSERT INTO derived_files(id,asset_id,run_id,kind,t_ms,volume,rel_key,sha256) VALUES(?,?,?,?,?,?,?,?)",
				f.id, l.assetID, runID, f.Kind, f.TMS, volume, f.key, f.sha); err != nil {
				return err
			}
		}
		switch r := res.(type) {
		case *ProbeResult:
			err = c.applyProbe(ctx, t, l, cam, r)
		case *PerceiveResult:
			err = c.applyPerceive(ctx, t, l, cam, runID, r)
		case *TranscribeResult:
			err = c.applyTranscribe(ctx, t, l, runID, r)
		case *IdentifyResult:
			err = c.applyIdentify(ctx, t, l, runID, r)
		case *DescribeResult:
			err = c.applyDescribe(ctx, t, l, runID, model, r)
		}
		if err != nil {
			return err
		}
		if err := exec(ctx, t, "UPDATE jobs SET state='SUCCEEDED', result_sha256=?, finished_at=?, lease_expires_at=NULL WHERE id=?", digest, c.now(), id); err != nil {
			return err
		}
		return c.emit(ctx, t, "asset.updated", l.assetID, l.cameraID)
	})
	if err != nil {
		return err
	}
	_ = os.RemoveAll(c.stagingDir(id, gen))
	if l.processor == "perceive" || l.processor == "identify" || l.processor == "probe" {
		if err := c.Reproject(ctx, l.assetID); err != nil {
			c.Log.Error("projection rebuild failed", "asset", l.assetID, "error", err)
		}
	}
	return nil
}

func parseResult(processor string, raw []byte, cam Camera) (any, []Artifact, error) {
	unit := func(v float64) bool { return v >= 0 && v <= 1 && !math.IsNaN(v) }
	checkArts := func(arts []Artifact, kinds ...string) error {
		if len(arts) > 64 {
			return invalid("too many artifacts")
		}
		seen := map[string]bool{}
		for _, a := range arts {
			if !artifactName.MatchString(a.Name) || seen[a.Name] || !slices.Contains(kinds, a.Kind) {
				return invalid("bad artifact %q", a.Name)
			}
			seen[a.Name] = true
		}
		return nil
	}
	switch processor {
	case "probe":
		r := &ProbeResult{}
		if err := decodeStrict(raw, r); err != nil {
			return nil, nil, err
		}
		if r.DurationMS <= 0 || r.Width <= 0 || r.Height <= 0 {
			return nil, nil, invalid("probe needs duration and dimensions")
		}
		if len(cam.Masks) > 0 && !slices.ContainsFunc(r.Artifacts, func(a Artifact) bool { return a.Kind == "proxy" }) {
			return nil, nil, invalid("a masked camera requires a masked proxy")
		}
		return r, r.Artifacts, checkArts(r.Artifacts, "thumbnail", "proxy")
	case "perceive":
		r := &PerceiveResult{}
		if err := decodeStrict(raw, r); err != nil {
			return nil, nil, err
		}
		if len(r.Tracks) > 500 {
			return nil, nil, invalid("too many tracks")
		}
		keys := map[string]bool{}
		for _, t := range r.Tracks {
			if keys[t.Key] || !slices.Contains(Categories, t.Category) || t.StartMS < 0 || t.EndMS < t.StartMS || !unit(t.Confidence) || len(t.Boxes) == 0 {
				return nil, nil, invalid("invalid track %q", t.Key)
			}
			keys[t.Key] = true
			for _, b := range t.Boxes {
				if !unit(b.X) || !unit(b.Y) || !unit(b.W) || !unit(b.H) || !unit(b.Score) {
					return nil, nil, invalid("box outside the frame in track %q", t.Key)
				}
			}
		}
		if err := checkPerception(r, keys); err != nil {
			return nil, nil, err
		}
		return r, r.Artifacts, checkArts(r.Artifacts, "keyframe")
	case "transcribe":
		r := &TranscribeResult{}
		if err := decodeStrict(raw, r); err != nil {
			return nil, nil, err
		}
		for _, s := range r.Segments {
			if !validSpan(s.StartMS, s.EndMS) || len(s.Text) > 4000 || (s.Speaker != nil && len(*s.Speaker) > 8) ||
				(s.Language != nil && *s.Language != "en" && *s.Language != "uk") {
				return nil, nil, invalid("invalid segment")
			}
		}
		if len(r.Sounds) > 500 {
			return nil, nil, invalid("too many sounds")
		}
		for _, s := range r.Sounds {
			if _, ok := soundWords[s.Label]; !ok || !validSpan(s.StartMS, s.EndMS) || !unit(s.Confidence) {
				return nil, nil, invalid("invalid sound")
			}
		}
		return r, nil, nil
	case "identify":
		r := &IdentifyResult{}
		if err := decodeStrict(raw, r); err != nil {
			return nil, nil, err
		}
		for _, e := range r.Embeddings {
			if !slices.Contains([]string{"face", "body", "pet"}, e.Kind) || len(e.Vector) < 16 || len(e.Vector) > 4096 || !unit(e.Quality) || e.ModelRev == "" {
				return nil, nil, invalid("invalid embedding")
			}
		}
		return r, r.Artifacts, checkArts(r.Artifacts, "crop")
	case "describe":
		r := &DescribeResult{}
		if err := decodeStrict(raw, r); err != nil {
			return nil, nil, err
		}
		if r.DescriptionEN == "" || r.DescriptionUK == "" || len(r.DescriptionEN) > 2000 || len(r.DescriptionUK) > 4000 || len(r.Actions) > 30 {
			return nil, nil, invalid("description missing or too long")
		}
		return r, nil, nil
	}
	return nil, nil, invalid("unknown processor")
}

func (c *Core) applyProbe(ctx context.Context, t q, l leased, cam Camera, r *ProbeResult) error {
	info := *r
	info.Artifacts = nil
	if err := exec(ctx, t, "UPDATE media_assets SET duration_ms=?, media_info=? WHERE id=?", r.DurationMS, js(info), l.assetID); err != nil {
		return err
	}
	if !r.HasAudio {
		return nil
	}
	return c.enqueue(ctx, t, "transcribe", l.assetID, cam, l.reprocess, priorities["transcribe"])
}

var categoryWords = map[string]string{
	"person": "person людина", "cat": "cat кіт кішка", "dog": "dog пес собака", "bird": "bird птах",
	"car": "car машина авто", "truck": "truck вантажівка", "bicycle": "bicycle велосипед",
	"motorcycle": "motorcycle мотоцикл", "package": "package посилка пакунок", "object": "object предмет",
}

func iou(a, b Box) float64 {
	x := math.Max(0, math.Min(a.X+a.W, b.X+b.W)-math.Max(a.X, b.X))
	y := math.Max(0, math.Min(a.Y+a.H, b.Y+b.H)-math.Max(a.Y, b.Y))
	inter := x * y
	if u := a.W*a.H + b.W*b.H - inter; u > 0 {
		return inter / u
	}
	return 0
}

// sameTrack reports whether two tracks of one clip overlap in time and space.
func sameTrack(a, b []Box) bool {
	n, sum := 0, 0.0
	for _, x := range a {
		for _, y := range b {
			if d := x.TMS - y.TMS; d > -250 && d < 250 {
				n++
				sum += iou(x, y)
				break
			}
		}
	}
	return n > 0 && sum/float64(n) >= 0.5
}

type correctedTrack struct {
	id, category string
	entity       sql.NullString
	confirmed    bool
	override     sql.NullString
	boxes        []Box
}

func (c *Core) applyPerceive(ctx context.Context, t *sql.Tx, l leased, cam Camera, runID string, r *PerceiveResult) error {
	// Corrections must survive reprocessing: remember what people told us about
	// the tracks of earlier runs.
	var old []correctedTrack
	err := each(ctx, t, func(rows *sql.Rows) error {
		var o correctedTrack
		var boxes string
		var certainty sql.NullString
		if err := rows.Scan(&o.id, &o.category, &o.override, &boxes, &o.entity, &certainty); err != nil {
			return err
		}
		o.confirmed = certainty.Valid
		old = append(old, o)
		if err := json.Unmarshal([]byte(boxes), &old[len(old)-1].boxes); err != nil {
			return err
		}
		return nil
	}, `SELECT t.id,t.category,t.corrected_category,t.boxes,h.entity_id,h.certainty FROM tracks t
		JOIN processor_runs r ON r.id=t.run_id
		LEFT JOIN identity_hypotheses h ON h.track_id=t.id AND h.status='current' AND h.method='correction'
		WHERE t.asset_id=? AND r.status='superseded' AND (h.id IS NOT NULL OR t.corrected_category IS NOT NULL)
		ORDER BY r.finished_at DESC`, l.assetID)
	if err != nil {
		return err
	}
	words := map[string]bool{}
	ids := map[string]string{}
	for _, tr := range r.Tracks {
		id := NewID()
		ids[tr.Key] = id
		var override any
		var carried *correctedTrack
		for i := range old {
			if sameTrack(old[i].boxes, tr.Boxes) {
				carried = &old[i]
				break
			}
		}
		if carried != nil && carried.override.Valid {
			override = carried.override.String
		}
		if err := exec(ctx, t, "INSERT INTO tracks(id,run_id,asset_id,category,label,start_ms,end_ms,confidence,boxes,corrected_category) VALUES(?,?,?,?,?,?,?,?,?,?)",
			id, runID, l.assetID, tr.Category, tr.Label, tr.StartMS, tr.EndMS, tr.Confidence, js(tr.Boxes), override); err != nil {
			return err
		}
		if carried != nil && carried.confirmed {
			certainty := "confirmed"
			if !carried.entity.Valid {
				certainty = "unknown"
			}
			if err := exec(ctx, t, "INSERT INTO identity_hypotheses(id,track_id,entity_id,score,certainty,method,created_at) VALUES(?,?,?,1,?,'correction',?)",
				NewID(), id, carried.entity, certainty, c.now()); err != nil {
				return err
			}
		}
		if err := exec(ctx, t, "INSERT INTO observations(id,run_id,asset_id,track_id,type,start_ms,end_ms,confidence) VALUES(?,?,?,?,?,?,?,?)",
			NewID(), runID, l.assetID, id, "detected:"+tr.Category, tr.StartMS, tr.EndMS, tr.Confidence); err != nil {
			return err
		}
		words[tr.Category] = true
		if o, ok := override.(string); ok {
			delete(words, tr.Category)
			words[o] = true
		}
	}
	if err := c.applyAttention(ctx, t, l, runID, r, ids); err != nil {
		return err
	}
	if err := c.indexLabels(ctx, t, l.assetID, runID, words); err != nil {
		return err
	}
	for _, p := range []string{"identify", "describe"} {
		if len(r.Tracks) == 0 {
			break
		}
		if err := c.enqueue(ctx, t, p, l.assetID, cam, l.reprocess, priorities[p]); err != nil {
			return err
		}
	}
	return nil
}

func (c *Core) indexLabels(ctx context.Context, t q, assetID, runID string, categories map[string]bool) error {
	if err := exec(ctx, t, "DELETE FROM search_documents WHERE asset_id=? AND source='label' AND run_id IN (SELECT id FROM processor_runs WHERE processor='perceive')", assetID); err != nil {
		return err
	}
	var text []string
	for _, cat := range Categories {
		if categories[cat] {
			text = append(text, categoryWords[cat])
		}
	}
	if len(text) == 0 {
		return nil
	}
	return c.indexText(ctx, t, assetID, runID, "label", "", strings.Join(text, " "))
}

func (c *Core) indexText(ctx context.Context, t q, assetID, runID, source, lang, text string) error {
	return exec(ctx, t, "INSERT INTO search_documents(asset_id,run_id,source,language,text) VALUES(?,?,?,?,?)", assetID, runID, source, lang, text)
}

func (c *Core) applyTranscribe(ctx context.Context, t q, l leased, runID string, r *TranscribeResult) error {
	if err := exec(ctx, t, "DELETE FROM search_documents WHERE asset_id=? AND (source='transcript' OR (source='label' AND run_id IN (SELECT id FROM processor_runs WHERE processor='transcribe')))", l.assetID); err != nil {
		return err
	}
	lang := ""
	if r.Language != nil {
		lang = *r.Language
	}
	var all []string
	for _, s := range r.Segments {
		if err := exec(ctx, t, "INSERT INTO transcripts(id,run_id,asset_id,language,start_ms,end_ms,text,confidence,speaker) VALUES(?,?,?,?,?,?,?,?,?)",
			NewID(), runID, l.assetID, cmp.Or(s.Language, r.Language), s.StartMS, s.EndMS, s.Text, s.Confidence, s.Speaker); err != nil {
			return err
		}
		all = append(all, s.Text)
	}
	if err := c.applySounds(ctx, t, l, runID, r.Sounds); err != nil {
		return err
	}
	if len(all) == 0 {
		return nil
	}
	return c.indexText(ctx, t, l.assetID, runID, "transcript", lang, strings.Join(all, " "))
}

func (c *Core) applyDescribe(ctx context.Context, t q, l leased, runID, model string, r *DescribeResult) error {
	if err := exec(ctx, t, "DELETE FROM search_documents WHERE asset_id=? AND source='description'", l.assetID); err != nil {
		return err
	}
	for lang, text := range map[string]string{"en": r.DescriptionEN, "uk": r.DescriptionUK} {
		if err := exec(ctx, t, "INSERT INTO clip_descriptions(id,run_id,asset_id,language,text,actions,model) VALUES(?,?,?,?,?,?,?)",
			NewID(), runID, l.assetID, lang, text, js(r.Actions), model); err != nil {
			return err
		}
		plain, err := c.render(ctx, t, lang, text, false) // the index keeps no names
		if err != nil {
			return err
		}
		if err := c.indexText(ctx, t, l.assetID, runID, "description", lang, plain); err != nil {
			return err
		}
	}
	return nil
}

func encodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func decodeVec(b []byte) []float32 {
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

// cosine is 0 for incompatible or degenerate vectors.
func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}
