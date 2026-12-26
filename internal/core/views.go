package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Clip struct {
	AssetID      string        `json:"asset_id"`
	CameraID     string        `json:"camera_id"`
	CameraName   string        `json:"camera_name"`
	Start        *string       `json:"start"`
	TimeBasis    string        `json:"time_basis"`
	DurationMS   *int64        `json:"duration_ms"`
	State        string        `json:"state"`
	Analysis     string        `json:"analysis"`
	Pinned       bool          `json:"pinned"`
	ThumbnailURL *string       `json:"thumbnail_url"`
	MediaURL     *string       `json:"media_url"`
	Categories   []string      `json:"categories"`
	Identities   []IdentityRef `json:"identities"`
	Description  *string       `json:"description"`
	EpisodeID    *string       `json:"episode_id"`
	startMS      sql.NullInt64
}

const clipSelect = `SELECT a.id,a.camera_id,c.name,a.start_at,e.time_basis,a.duration_ms,a.state,a.pinned,
	c.p_identity,c.p_describe,c.p_analysis FROM media_assets a JOIN cameras c ON c.id=a.camera_id JOIN source_events e ON e.id=a.event_id`

type clipRow struct {
	Clip
	identity, describe, analysis bool
}

func (c *Core) clips(ctx context.Context, lang, where string, args ...any) ([]Clip, error) {
	var rows []clipRow
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var k clipRow
		var dur sql.NullInt64
		if err := r.Scan(&k.AssetID, &k.CameraID, &k.CameraName, &k.startMS, &k.TimeBasis, &dur, &k.State, &k.Pinned, &k.identity, &k.describe, &k.analysis); err != nil {
			return err
		}
		if dur.Valid {
			k.DurationMS = &dur.Int64
		}
		k.Start = c.atPtr(k.startMS)
		rows = append(rows, k)
		return nil
	}, clipSelect+" "+where, args...)
	if err != nil {
		return nil, err
	}
	out := []Clip{}
	for _, k := range rows {
		if err := c.fillClip(ctx, lang, &k); err != nil {
			return nil, err
		}
		out = append(out, k.Clip)
	}
	return out, nil
}

// fillClip adds derived information, gated by the camera's current policy.
func (c *Core) fillClip(ctx context.Context, lang string, k *clipRow) error {
	x := c.DB.Read
	k.Categories, k.Identities = []string{}, []IdentityRef{}
	var pending, failed, done int
	if err := x.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state IN ('PENDING','RUNNING')), count(*) FILTER (WHERE state='PERMANENT_FAILURE'),
		count(*) FILTER (WHERE state='SUCCEEDED' AND processor='perceive') FROM jobs WHERE asset_id=?`, k.AssetID).Scan(&pending, &failed, &done); err != nil {
		return err
	}
	switch {
	case !k.analysis:
		k.Analysis = "disabled"
	case done > 0 && pending == 0 && failed == 0:
		k.Analysis = "done"
	case done > 0:
		k.Analysis = "partial"
	case pending > 0:
		k.Analysis = "pending"
	default:
		k.Analysis = "none"
	}
	if k.State == "available" {
		u := "/api/v1/assets/" + k.AssetID + "/media"
		k.MediaURL = &u
		var n int
		if err := x.QueryRowContext(ctx, "SELECT count(*) FROM derived_files d JOIN processor_runs r ON r.id=d.run_id WHERE d.asset_id=? AND d.kind='thumbnail' AND r.status='current'", k.AssetID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			t := "/api/v1/assets/" + k.AssetID + "/thumbnail"
			k.ThumbnailURL = &t
		}
	}
	var ep sql.NullString
	err := x.QueryRowContext(ctx, `SELECT v.episode_id FROM episode_assets m JOIN episode_revisions v ON v.id=m.revision_id AND v.status='current' WHERE m.asset_id=?`, k.AssetID).Scan(&ep)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if ep.Valid {
		k.EpisodeID = &ep.String
	}
	if !k.analysis {
		return nil
	}
	if err := each(ctx, x, func(r *sql.Rows) error {
		var s string
		err := r.Scan(&s)
		k.Categories = append(k.Categories, s)
		return err
	}, `SELECT DISTINCT COALESCE(t.corrected_category,t.category) FROM tracks t JOIN processor_runs r ON r.id=t.run_id AND r.status='current' WHERE t.asset_id=? ORDER BY 1`, k.AssetID); err != nil {
		return err
	}
	if k.identity {
		if err := each(ctx, x, func(r *sql.Rows) error {
			var ref IdentityRef
			var id, name string
			if err := r.Scan(&id, &name, &ref.Confidence, &ref.Certainty); err != nil {
				return err
			}
			ref.EntityID, ref.Name = &id, &name
			k.Identities = append(k.Identities, ref)
			return nil
		}, `SELECT e.id,e.name,max(h.score),h.certainty FROM identity_hypotheses h JOIN entities e ON e.id=h.entity_id AND e.status='active'
			JOIN tracks t ON t.id=h.track_id JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			WHERE t.asset_id=? AND h.status='current' GROUP BY e.id ORDER BY 3 DESC`, k.AssetID); err != nil {
			return err
		}
	}
	if k.describe {
		var d sql.NullString
		err := x.QueryRowContext(ctx, `SELECT d.text FROM clip_descriptions d JOIN processor_runs r ON r.id=d.run_id AND r.status='current'
			WHERE d.asset_id=? AND d.language=?`, k.AssetID, cmpOr(lang, "en")).Scan(&d)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if d.Valid {
			shown, err := c.describeText(ctx, x, cmpOr(lang, "en"), k.AssetID, d.String)
			if err != nil {
				return err
			}
			k.Description = &shown
		}
	}
	return nil
}

type Coverage struct {
	CameraID   string `json:"camera_id"`
	CameraName string `json:"camera_name"`
	From       string `json:"from"`
	To         string `json:"to"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
}

// Coverage describes what is known about the searched interval, including
// recordings that exist but have not been processed yet.
func (c *Core) Coverage(ctx context.Context, from, to int64, cameraID string) ([]Coverage, error) {
	out := []Coverage{}
	add := func(r *sql.Rows) error {
		var v Coverage
		var a, b int64
		if err := r.Scan(&v.CameraID, &v.CameraName, &a, &b, &v.Kind, &v.Detail); err != nil {
			return err
		}
		v.From, v.To = c.At(max(a, from)), c.At(min(b, to))
		out = append(out, v)
		return nil
	}
	if err := each(ctx, c.DB.Read, add, `SELECT r.camera_id,c.name,r.from_at,COALESCE(r.to_at,?3),r.kind,r.reason FROM coverage_records r JOIN cameras c ON c.id=r.camera_id
		WHERE r.from_at<=?2 AND COALESCE(r.to_at,?3)>=?1 AND COALESCE(r.to_at,?3)-r.from_at>=1000 AND (?4='' OR r.camera_id=?4) ORDER BY r.from_at LIMIT 500`, from, to, c.now(), cameraID); err != nil {
		return nil, err
	}
	err := each(ctx, c.DB.Read, add, `SELECT a.camera_id,c.name,min(a.start_at),max(a.start_at),'unprocessed',count(*)||' recording(s) not fully analysed'
		FROM media_assets a JOIN cameras c ON c.id=a.camera_id
		WHERE a.start_at BETWEEN ?1 AND ?2 AND (?3='' OR a.camera_id=?3)
		AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.asset_id=a.id AND j.processor='perceive' AND j.state='SUCCEEDED')
		GROUP BY a.camera_id`, from, to, cameraID)
	return out, err
}

type TimelineQuery struct {
	From, To                 *time.Time
	Camera, Category, Entity string
	Cursor, Lang             string
	Limit                    int
}

type Timeline struct {
	Items      []Clip     `json:"items"`
	NextCursor *string    `json:"next_cursor"`
	Coverage   []Coverage `json:"coverage"`
}

// Timeline lists clips newest first. Clips without a known time sort last.
func (c *Core) Timeline(ctx context.Context, in TimelineQuery) (Timeline, error) {
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 30
	}
	from, to := c.now()-7*86_400_000, c.now()+86_400_000
	where := []string{"a.state<>'erased'"}
	var args []any
	arg := func(cond string, v ...any) {
		where = append(where, cond)
		args = append(args, v...)
	}
	if in.From != nil {
		from = in.From.UnixMilli()
		arg("a.start_at>=?", from)
	}
	if in.To != nil {
		to = in.To.UnixMilli()
		arg("a.start_at<?", to)
	}
	camID := ""
	if in.Camera != "" {
		cam, err := camera(ctx, c.DB.Read, in.Camera)
		if err != nil {
			return Timeline{}, err
		}
		camID = cam.ID
		arg("a.camera_id=?", camID)
	}
	if in.Category != "" {
		arg(`c.p_analysis=1 AND EXISTS(SELECT 1 FROM tracks t JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			WHERE t.asset_id=a.id AND COALESCE(t.corrected_category,t.category)=?)`, in.Category)
	}
	if in.Entity != "" {
		arg(`c.p_identity=1 AND EXISTS(SELECT 1 FROM identity_hypotheses h JOIN tracks t ON t.id=h.track_id JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			WHERE t.asset_id=a.id AND h.status='current' AND h.entity_id=?)`, in.Entity)
	}
	if in.Cursor != "" {
		ts, id, ok := strings.Cut(in.Cursor, "_")
		n, err := strconv.ParseInt(ts, 10, 64)
		if !ok || err != nil {
			return Timeline{}, invalid("bad cursor")
		}
		arg("(COALESCE(a.start_at,0),a.id)<(?,?)", n, id)
	}
	args = append(args, in.Limit+1)
	items, err := c.clips(ctx, in.Lang, "WHERE "+strings.Join(where, " AND ")+" ORDER BY COALESCE(a.start_at,0) DESC, a.id DESC LIMIT ?", args...)
	if err != nil {
		return Timeline{}, err
	}
	out := Timeline{Items: items}
	if len(items) > in.Limit {
		out.Items = items[:in.Limit]
		last := out.Items[in.Limit-1]
		var ms int64
		if last.startMS.Valid {
			ms = last.startMS.Int64
		}
		next := strconv.FormatInt(ms, 10) + "_" + last.AssetID
		out.NextCursor = &next
	}
	out.Coverage, err = c.Coverage(ctx, from, to, camID)
	return out, err
}

type Track struct {
	ID         string          `json:"id"`
	Category   string          `json:"category"`
	StartMS    int64           `json:"start_ms"`
	EndMS      int64           `json:"end_ms"`
	Confidence float64         `json:"confidence"`
	Identities []IdentityRef   `json:"identities"`
	Revision   int             `json:"revision"`
	Boxes      json.RawMessage `json:"boxes"`
}

type Transcript struct {
	StartMS  int64   `json:"start_ms"`
	EndMS    int64   `json:"end_ms"`
	Text     string  `json:"text"`
	Language *string `json:"language"`
	Speaker  *string `json:"speaker"`
}

type Description struct {
	ID       string `json:"id"`
	Language string `json:"language"`
	Text     string `json:"text"`
	Origin   string `json:"origin"`
	Model    string `json:"model"`
	// Actions are model candidates for the clip, never observations.
	Actions []Action `json:"actions"`
}

type Run struct {
	Processor  string `json:"processor"`
	Version    string `json:"version"`
	ModelRev   string `json:"model_rev"`
	FinishedAt string `json:"finished_at"`
	Status     string `json:"status"`
}

type AssetDetail struct {
	Clip
	Tracks       []Track         `json:"tracks"`
	Transcripts  []Transcript    `json:"transcripts"`
	Descriptions []Description   `json:"descriptions"`
	Provenance   []Run           `json:"provenance"`
	Interactions []TrackRelation `json:"interactions"`
	Sounds       []Sound         `json:"sounds"`
}

// Asset returns everything currently permitted about one clip.
func (c *Core) Asset(ctx context.Context, id, lang string) (AssetDetail, error) {
	out := AssetDetail{Interactions: []TrackRelation{}, Sounds: []Sound{}, Tracks: []Track{}, Transcripts: []Transcript{}, Descriptions: []Description{}, Provenance: []Run{}}
	clips, err := c.clips(ctx, lang, "WHERE a.id=? AND a.state<>'erased'", id)
	if err != nil {
		return out, err
	}
	if len(clips) == 0 {
		return out, ErrNotFound
	}
	out.Clip = clips[0]
	cam, err := camera(ctx, c.DB.Read, out.CameraID)
	if err != nil {
		return out, err
	}
	x := c.DB.Read
	if cam.Policy.Analysis {
		if err := each(ctx, x, func(r *sql.Rows) error {
			var t Track
			var boxes string
			err := r.Scan(&t.ID, &t.Category, &t.StartMS, &t.EndMS, &t.Confidence, &t.Revision, &boxes)
			t.Boxes, t.Identities = json.RawMessage(boxes), []IdentityRef{}
			out.Tracks = append(out.Tracks, t)
			return err
		}, `SELECT t.id,COALESCE(t.corrected_category,t.category),t.start_ms,t.end_ms,t.confidence,t.revision,t.boxes FROM tracks t
			JOIN processor_runs r ON r.id=t.run_id AND r.status='current' WHERE t.asset_id=? ORDER BY t.start_ms,t.id`, id); err != nil {
			return out, err
		}
		if out.Interactions, err = c.interactions(ctx, x, id); err != nil {
			return out, err
		}
		if cam.Policy.Identity {
			for i := range out.Tracks {
				if out.Tracks[i].Identities, err = c.identities(ctx, x, out.Tracks[i].ID); err != nil {
					return out, err
				}
			}
		}
	}
	if cam.Policy.Analysis && cam.Policy.Audio {
		if err := each(ctx, x, func(r *sql.Rows) error {
			var t Transcript
			err := r.Scan(&t.StartMS, &t.EndMS, &t.Text, &t.Language, &t.Speaker)
			out.Transcripts = append(out.Transcripts, t)
			return err
		}, `SELECT t.start_ms,t.end_ms,t.text,t.language,t.speaker FROM transcripts t JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			WHERE t.asset_id=? ORDER BY t.start_ms`, id); err != nil {
			return out, err
		}
	}
	if cam.Policy.Analysis && cam.Policy.Audio {
		if out.Sounds, err = c.sounds(ctx, x, id); err != nil {
			return out, err
		}
	}
	if cam.Policy.Analysis && cam.Policy.Describe {
		if err := each(ctx, x, func(r *sql.Rows) error {
			d := Description{Origin: "inferred"}
			var actions string
			if err := r.Scan(&d.ID, &d.Language, &d.Text, &d.Model, &actions); err != nil {
				return err
			}
			err := unjs(actions, &d.Actions)
			out.Descriptions = append(out.Descriptions, d)
			return err
		}, `SELECT d.id,d.language,d.text,d.model,d.actions FROM clip_descriptions d JOIN processor_runs r ON r.id=d.run_id AND r.status='current'
			WHERE d.asset_id=? ORDER BY d.language`, id); err != nil {
			return out, err
		}
		for i := range out.Descriptions {
			d := &out.Descriptions[i]
			if d.Text, err = c.describeText(ctx, x, d.Language, id, d.Text); err != nil {
				return out, err
			}
			for j := range d.Actions {
				if d.Actions[j].Action, err = c.render(ctx, x, d.Language, d.Actions[j].Action, true); err != nil {
					return out, err
				}
			}
		}
	}
	err = each(ctx, x, func(r *sql.Rows) error {
		var v Run
		var at int64
		err := r.Scan(&v.Processor, &v.Version, &v.ModelRev, &at, &v.Status)
		v.FinishedAt = c.At(at)
		out.Provenance = append(out.Provenance, v)
		return err
	}, "SELECT processor,version,model_rev,finished_at,status FROM processor_runs WHERE asset_id=? ORDER BY finished_at", id)
	return out, err
}

// MediaFile resolves the bytes a signed-in user may play. A masked camera only
// serves the masked rendition; its unmasked original is for administrators who
// ask for it explicitly.
func (c *Core) MediaFile(ctx context.Context, assetID, kind string, rawOriginal bool) (volume, key string, err error) {
	var state, vol, rel, masks string
	var capture bool
	err = c.DB.Read.QueryRowContext(ctx, "SELECT a.state,a.volume,a.rel_key,c.masks,c.p_capture FROM media_assets a JOIN cameras c ON c.id=a.camera_id WHERE a.id=?", assetID).
		Scan(&state, &vol, &rel, &masks, &capture)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	} else if err != nil {
		return "", "", err
	}
	if state != "available" {
		return "", "", ErrNotFound
	}
	derived := func(k string) (string, string, error) {
		var v, p string
		err := c.DB.Read.QueryRowContext(ctx, `SELECT d.volume,d.rel_key FROM derived_files d JOIN processor_runs r ON r.id=d.run_id AND r.status='current'
			WHERE d.asset_id=? AND d.kind=? LIMIT 1`, assetID, k).Scan(&v, &p)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", ErrNotFound
		}
		return v, p, err
	}
	if kind == "thumbnail" {
		return derived("thumbnail")
	}
	v, p, err := derived("proxy")
	masked := masks != "[]"
	switch {
	case masked && rawOriginal:
		return vol, rel, nil
	case masked:
		return v, p, err
	case errors.Is(err, ErrNotFound):
		return vol, rel, nil
	}
	return v, p, err
}

type Episode struct {
	ID         string        `json:"id"`
	Revision   int           `json:"revision"`
	Start      string        `json:"start"`
	End        string        `json:"end"`
	Confidence float64       `json:"confidence"`
	Cameras    []string      `json:"cameras"`
	Categories []string      `json:"categories"`
	Entities   []IdentityRef `json:"entities"`
	Clips      []Clip        `json:"clips"`
	Note       string        `json:"note"`
}

func addUnique(list []string, v string) []string {
	if !slices.Contains(list, v) {
		return append(list, v)
	}
	return list
}

func (c *Core) episodes(ctx context.Context, lang, where string, args ...any) ([]Episode, error) {
	var out []Episode
	var revs []string
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		e := Episode{Cameras: []string{}, Categories: []string{}, Entities: []IdentityRef{}}
		var a, b int64
		var rev string
		if err := r.Scan(&rev, &e.ID, &e.Revision, &a, &b, &e.Confidence, &e.Note); err != nil {
			return err
		}
		e.Start, e.End = c.At(a), c.At(b)
		out, revs = append(out, e), append(revs, rev)
		return nil
	}, "SELECT v.id,v.episode_id,v.revision,v.start_at,v.end_at,v.confidence,v.note FROM episode_revisions v WHERE v.status='current' AND "+where, args...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		e := &out[i]
		e.Clips, err = c.clips(ctx, lang, "JOIN episode_assets m ON m.asset_id=a.id WHERE m.revision_id=? AND a.state<>'erased' ORDER BY a.start_at", revs[i])
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, k := range e.Clips {
			e.Cameras = addUnique(e.Cameras, k.CameraName)
			for _, cat := range k.Categories {
				e.Categories = addUnique(e.Categories, cat)
			}
			for _, id := range k.Identities {
				if !seen[*id.EntityID] {
					seen[*id.EntityID] = true
					e.Entities = append(e.Entities, id)
				}
			}
		}
	}
	if out == nil {
		out = []Episode{}
	}
	return out, nil
}

// Episodes lists current episode revisions, newest first.
func (c *Core) Episodes(ctx context.Context, lang string, from, to int64, limit int) ([]Episode, error) {
	return c.episodes(ctx, lang, "v.start_at>=? AND v.start_at<? ORDER BY v.start_at DESC LIMIT ?", from, to, limit)
}

// Episode returns one current episode.
func (c *Core) Episode(ctx context.Context, lang, id string) (Episode, error) {
	e, err := c.episodes(ctx, lang, "v.episode_id=?", id)
	if err != nil || len(e) == 0 {
		return Episode{}, cmpErr(err, ErrNotFound)
	}
	return e[0], nil
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
