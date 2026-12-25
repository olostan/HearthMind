package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"slices"
	"sort"
)

type JobRow struct {
	ID            string  `json:"id"`
	Processor     string  `json:"processor"`
	State         string  `json:"state"`
	AssetID       string  `json:"asset_id"`
	Attempts      int     `json:"attempts"`
	BlockedReason *string `json:"blocked_reason"`
	LastError     *string `json:"last_error"`
}

// Jobs lists the newest jobs, optionally in one state.
func (c *Core) Jobs(ctx context.Context, state string, limit int) ([]JobRow, error) {
	out := []JobRow{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var j JobRow
		err := r.Scan(&j.ID, &j.Processor, &j.State, &j.AssetID, &j.Attempts, &j.BlockedReason, &j.LastError)
		out = append(out, j)
		return err
	}, "SELECT id,processor,state,asset_id,attempts,blocked_reason,last_error FROM jobs WHERE (?1='' OR state=?1) ORDER BY created_at DESC LIMIT ?2", state, limit)
	return out, err
}

type ReviewItem struct {
	TrackID    string        `json:"track_id"`
	AssetID    string        `json:"asset_id"`
	Category   string        `json:"category"`
	Start      *string       `json:"start"`
	CameraName string        `json:"camera_name"`
	Candidates []IdentityRef `json:"candidates"`
	Picture    *Picture      `json:"picture"`
	// Group is shared by sightings that look like the same subject.
	Group string `json:"group"`
	// Visit is shared by sightings that are one subject coming and going.
	Visit string `json:"visit"`
	// Auto marks a name already in use without anybody having confirmed it.
	Auto bool `json:"auto"`
	// Labelled is the name somebody gave, on sightings whose label looks wrong.
	Labelled string `json:"labelled,omitempty"`
}

// Recognising counts clips whose people are not yet ready for review.
func (c *Core) Recognising(ctx context.Context) (int, error) {
	var n int
	err := c.DB.Read.QueryRowContext(ctx, `SELECT count(DISTINCT j.asset_id) FROM jobs j JOIN media_assets a ON a.id=j.asset_id AND a.state='available'
		JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1 AND c.p_analysis=1
		WHERE j.processor IN ('perceive','identify') AND j.state IN ('PENDING','RUNNING')`).Scan(&n)
	return n, err
}

// reviewLimit bounds each half of the review queue.
const reviewLimit = 300

// ReviewQueue lists recent people and pets nobody has confirmed.
func (c *Core) ReviewQueue(ctx context.Context) ([]ReviewItem, error) {
	out := []ReviewItem{}
	// Sightings still needing a name and those already named automatically each get
	// their own limit, so a long backlog of the first never hides the second.
	var err error
	for _, part := range []struct{ named, limit int }{{0, reviewLimit}, {1, reviewLimit}} {
		err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
			var v ReviewItem
			var start sql.NullInt64
			if err := r.Scan(&v.TrackID, &v.AssetID, &v.Category, &start, &v.CameraName); err != nil {
				return err
			}
			v.Start = c.atPtr(start)
			out = append(out, v)
			return nil
		}, `SELECT t.id,a.id,COALESCE(t.corrected_category,t.category),a.start_at,c.name FROM tracks t
		JOIN processor_runs r ON r.id=t.run_id AND r.status='current' JOIN media_assets a ON a.id=t.asset_id
		JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1 AND c.p_analysis=1
		WHERE a.state='available' AND COALESCE(t.corrected_category,t.category) IN ('person','cat','dog')
		AND NOT EXISTS(SELECT 1 FROM identity_hypotheses h WHERE h.track_id=t.id AND h.status='current' AND h.method='correction')
		-- Until recognition has looked there is neither a suggestion nor a group.
		AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.asset_id=a.id AND j.processor='identify' AND j.state IN ('PENDING','RUNNING'))
		AND EXISTS(SELECT 1 FROM identity_hypotheses h WHERE h.track_id=t.id AND h.status='current' AND h.certainty='likely')=?
		ORDER BY a.start_at DESC,t.start_ms LIMIT ?`, part.named, part.limit)
		if err != nil {
			return nil, err
		}
	}
	for i := range out {
		if out[i].Candidates, err = c.identities(ctx, c.DB.Read, out[i].TrackID); err != nil {
			return nil, err
		}
		if p, _, _, err := c.picture(ctx, out[i].TrackID); err == nil {
			out[i].Picture = &p
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	// Nobody can say who is in a sighting they cannot see, and a blind "confirm"
	// would teach recognition from it.
	out = slices.DeleteFunc(out, func(v ReviewItem) bool { return v.Picture == nil })
	// What still needs a name comes first, and is grouped by itself.
	for i := range out {
		out[i].Auto = len(out[i].Candidates) > 0 && out[i].Candidates[0].Certainty == "likely"
	}
	sort.SliceStable(out, func(i, j int) bool { return !out[i].Auto && out[j].Auto })
	split := len(out)
	if i := slices.IndexFunc(out, func(v ReviewItem) bool { return v.Auto }); i >= 0 {
		split = i
	}
	for _, part := range [][]ReviewItem{out[:split], out[split:]} {
		if err := c.group(ctx, part); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Picture is where a track appears in one of its clip's saved frames, as
// fractions of the frame.
type Picture struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// picture picks the saved frame that shows a track largest and most clearly.
func (c *Core) picture(ctx context.Context, trackID string) (best Picture, volume, key string, _ error) {
	score := 0.0
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var at int
		var vol, rel, boxes string
		if err := r.Scan(&at, &vol, &rel, &boxes); err != nil {
			return err
		}
		var all []struct {
			T     int     `json:"t_ms"`
			X     float64 `json:"x"`
			Y     float64 `json:"y"`
			W     float64 `json:"w"`
			H     float64 `json:"h"`
			Score float64 `json:"score"`
		}
		if err := json.Unmarshal([]byte(boxes), &all); err != nil {
			return err
		}
		for _, b := range all {
			if s := b.W * b.H * b.Score; b.T == at && s > score {
				score, best, volume, key = s, Picture{b.X, b.Y, b.W, b.H}, vol, rel
			}
		}
		return nil
	}, `SELECT d.t_ms,d.volume,d.rel_key,t.boxes FROM tracks t
		JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
		JOIN media_assets a ON a.id=t.asset_id AND a.state='available'
		JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1 AND c.p_analysis=1
		JOIN derived_files d ON d.run_id=t.run_id AND d.kind='keyframe'
		WHERE t.id=?`, trackID)
	if err == nil && key == "" {
		err = ErrNotFound
	}
	return best, volume, key, err
}

// PictureJPEG cuts the subject, with a small margin, out of the saved frame. A
// phone then needs no layout tricks and downloads kilobytes, not whole frames.
func (c *Core) PictureJPEG(ctx context.Context, trackID string) ([]byte, error) {
	box, vol, key, err := c.picture(ctx, trackID)
	if err != nil {
		return nil, err
	}
	f, err := c.Files.Open(vol, key)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	frame, err := jpeg.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("saved frame: %w", err)
	}
	part, ok := frame.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return nil, errors.New("saved frame cannot be cropped")
	}
	size := frame.Bounds()
	w, h := float64(size.Dx()), float64(size.Dy())
	area := image.Rect(int((box.X-box.W*0.1)*w), int((box.Y-box.H*0.1)*h),
		int((box.X+box.W*1.1)*w)+1, int((box.Y+box.H*1.1)*h)+1).Add(size.Min).Intersect(size)
	if area.Empty() {
		return nil, ErrNotFound
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, part.SubImage(area), &jpeg.Options{Quality: 85})
	return out.Bytes(), err
}

type Sighting struct {
	AssetID    string  `json:"asset_id"`
	Start      *string `json:"start"`
	CameraName string  `json:"camera_name"`
	Confidence float64 `json:"confidence"`
	Certainty  string  `json:"certainty"`
}

type EntityDetail struct {
	Entity
	Sightings    []Sighting       `json:"sightings"`
	SampleList   []Sample         `json:"sample_list"`
	Stated       []StatedLocation `json:"stated_locations"`
	Restrictions Restrictions     `json:"restrictions"`
}

// EntityDetail returns an identity and its recent sightings on cameras where
// identity is currently permitted.
func (c *Core) EntityDetail(ctx context.Context, id string) (EntityDetail, error) {
	out := EntityDetail{Sightings: []Sighting{}}
	all, err := c.Entities(ctx)
	if err != nil {
		return out, err
	}
	found := false
	for _, e := range all {
		if e.ID == id {
			out.Entity, found = e, true
		}
	}
	if !found {
		return out, ErrNotFound
	}
	err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s Sighting
		var start sql.NullInt64
		err := r.Scan(&s.AssetID, &start, &s.CameraName, &s.Confidence, &s.Certainty)
		s.Start = c.atPtr(start)
		out.Sightings = append(out.Sightings, s)
		return err
	}, `SELECT a.id,a.start_at,c.name,max(h.score),h.certainty FROM identity_hypotheses h JOIN tracks t ON t.id=h.track_id
		JOIN processor_runs r ON r.id=t.run_id AND r.status='current' JOIN media_assets a ON a.id=t.asset_id
		JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1
		WHERE h.entity_id=? AND h.status='current' AND a.state<>'erased' GROUP BY a.id ORDER BY a.start_at DESC LIMIT 100`, id)
	if err != nil {
		return out, err
	}
	if out.SampleList, err = c.samples(ctx, id); err != nil {
		return out, err
	}
	if out.Stated, err = c.statedLocations(ctx, id); err != nil {
		return out, err
	}
	err = c.DB.Read.QueryRowContext(ctx, "SELECT no_identify,no_routines FROM entities WHERE id=?", id).Scan(&out.Restrictions.NoIdentify, &out.Restrictions.NoRoutines)
	return out, err
}

type Edge struct {
	From string `json:"from_camera"`
	To   string `json:"to_camera"`
	Min  int    `json:"min_seconds"`
	Max  int    `json:"max_seconds"`
}

// Topology lists possible movements between cameras.
func (c *Core) Topology(ctx context.Context) ([]Edge, error) {
	out := []Edge{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var e Edge
		err := r.Scan(&e.From, &e.To, &e.Min, &e.Max)
		out = append(out, e)
		return err
	}, "SELECT from_camera,to_camera,min_seconds,max_seconds FROM topology_edges ORDER BY 1,2")
	return out, err
}

// SetTopology replaces the camera graph and recomputes episodes.
func (c *Core) SetTopology(ctx context.Context, actor string, edges []Edge) error {
	if err := c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "DELETE FROM topology_edges"); err != nil {
			return err
		}
		for _, e := range edges {
			a, err := camera(ctx, t, e.From)
			if err != nil {
				return err
			}
			b, err := camera(ctx, t, e.To)
			if err != nil {
				return err
			}
			if a.ID == b.ID || e.Min < 0 || e.Max < e.Min || e.Max > 3600 {
				return invalid("edge needs two cameras and 0 <= min <= max <= 3600 seconds")
			}
			if err := exec(ctx, t, "INSERT INTO topology_edges VALUES(?,?,?,?)", a.ID, b.ID, e.Min, e.Max); err != nil {
				return err
			}
		}
		return c.audit(ctx, t, actor, "topology.set", map[string]any{"edges": len(edges)})
	}); err != nil {
		return err
	}
	return c.RebuildAll(ctx)
}

type Event struct {
	Seq  int64
	Type string
	Ref  string
}

// Events returns outbox entries after a cursor. resync is true when the cursor
// is older than what is retained.
func (c *Core) Events(ctx context.Context, after int64) (events []Event, resync bool, err error) {
	var first, last sql.NullInt64
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT min(seq),max(seq) FROM outbox_events").Scan(&first, &last); err != nil {
		return nil, false, err
	}
	if after > 0 && (first.Valid && after < first.Int64-1 || after > last.Int64) {
		return nil, true, nil
	}
	err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var e Event
		var ref sql.NullString
		err := r.Scan(&e.Seq, &e.Type, &ref)
		e.Ref = ref.String
		events = append(events, e)
		return err
	}, "SELECT seq,type,ref FROM outbox_events WHERE seq>? ORDER BY seq LIMIT 200", after)
	return events, false, err
}

// LastEventSeq is the cursor a new subscriber starts from.
func (c *Core) LastEventSeq(ctx context.Context) (int64, error) {
	var n int64
	err := c.DB.Read.QueryRowContext(ctx, "SELECT COALESCE(max(seq),0) FROM outbox_events").Scan(&n)
	return n, err
}

// QueueDepths counts jobs by "processor,state" for metrics.
func (c *Core) QueueDepths(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var k string
		var n int
		err := r.Scan(&k, &n)
		out[k] = n
		return err
	}, `SELECT processor||','||state,count(*) FROM jobs GROUP BY 1`)
	return out, err
}
