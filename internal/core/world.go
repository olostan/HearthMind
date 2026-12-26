package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// Evidence points at the moment that supports a statement.
type Evidence struct {
	AssetID    string `json:"asset_id"`
	StartMS    int64  `json:"start_ms"`
	EndMS      int64  `json:"end_ms"`
	CameraName string `json:"camera_name"`
	Time       string `json:"time"`
}

// Reproject updates the derived views affected by one clip.
func (c *Core) Reproject(ctx context.Context, assetID string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		var start sql.NullInt64
		if err := t.QueryRowContext(ctx, "SELECT start_at FROM media_assets WHERE id=?", assetID).Scan(&start); err != nil {
			return err
		}
		if start.Valid {
			if err := c.rebuildEpisodes(ctx, t, start.Int64, start.Int64); err != nil {
				return err
			}
		}
		return c.rebuildLastSeen(ctx, t)
	})
}

// RebuildAll recomputes every projection from stored history (I-9).
func (c *Core) RebuildAll(ctx context.Context) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		var lo, hi sql.NullInt64
		if err := t.QueryRowContext(ctx, "SELECT min(start_at),max(start_at) FROM media_assets").Scan(&lo, &hi); err != nil {
			return err
		}
		if lo.Valid {
			if err := c.rebuildEpisodes(ctx, t, lo.Int64, hi.Int64); err != nil {
				return err
			}
		}
		return c.rebuildLastSeen(ctx, t)
	})
}

// rebuildLastSeen keeps, per enrolled identity, the newest confirmed or likely
// sighting. It states where they were recorded, not where they are now.
func (c *Core) rebuildLastSeen(ctx context.Context, t q) error {
	if err := exec(ctx, t, "DELETE FROM beliefs WHERE prop='last_seen'"); err != nil {
		return err
	}
	if err := exec(ctx, t, `INSERT INTO beliefs(prop,subject,value,confidence,basis,observed_at,expires_at,support)
		SELECT 'last_seen', entity_id, json_object('camera_id',camera_id), score,
			CASE certainty WHEN 'confirmed' THEN 'user_said' ELSE 'inferred' END,
			at, at+?, json_array(json_object('asset_id',asset_id,'start_ms',start_ms,'end_ms',end_ms))
		FROM (SELECT h.entity_id,h.score,h.certainty,a.camera_id,a.id AS asset_id,t.start_ms,t.end_ms,a.start_at+t.end_ms AS at,
			ROW_NUMBER() OVER (PARTITION BY h.entity_id ORDER BY a.start_at+t.end_ms DESC, h.score DESC) AS n
			FROM identity_hypotheses h JOIN entities e ON e.id=h.entity_id AND e.status='active'
			JOIN tracks t ON t.id=h.track_id JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			JOIN media_assets a ON a.id=t.asset_id
			JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1
			WHERE h.status='current' AND h.certainty IN ('confirmed','likely') AND a.start_at IS NOT NULL AND a.state<>'erased')
		WHERE n=1`, c.Cfg.PresenceStale.Std().Milliseconds()); err != nil {
		return err
	}
	// A person's later statement outranks an earlier sighting, and only that.
	return exec(ctx, t, `INSERT INTO beliefs(prop,subject,value,confidence,basis,observed_at,expires_at,support)
		SELECT 'last_seen', entity_id, json_object('location',location), 1, 'user_said', at, at+?, '[]'
		FROM (SELECT c.target_id AS entity_id, json_extract(c.payload,'$.location') AS location, json_extract(c.payload,'$.at') AS at,
			ROW_NUMBER() OVER (PARTITION BY c.target_id ORDER BY json_extract(c.payload,'$.at') DESC, c.created_at DESC) AS n
			FROM corrections c JOIN entities e ON e.id=c.target_id AND e.status='active'
			WHERE c.type='location' AND json_extract(c.payload,'$.location') IS NOT NULL)
		WHERE n=1
		ON CONFLICT(prop,subject) DO UPDATE SET value=excluded.value, confidence=1, basis='user_said',
			observed_at=excluded.observed_at, expires_at=excluded.expires_at, support='[]'
		WHERE excluded.observed_at>beliefs.observed_at`, c.Cfg.PresenceStale.Std().Milliseconds())
}

type Belief struct {
	EntityID   string     `json:"entity_id"`
	Name       string     `json:"name"`
	Value      string     `json:"value"`
	CameraName *string    `json:"camera_name"`
	Location   *string    `json:"location"`
	ObservedAt *string    `json:"observed_at"`
	Confidence float64    `json:"confidence"`
	Status     string     `json:"status"` // current | stale | unknown
	Basis      string     `json:"basis"`
	Evidence   []Evidence `json:"evidence"`
	at         int64
}

func (c *Core) evidenceFor(ctx context.Context, x q, asset string, startMS, endMS int64) (Evidence, error) {
	e := Evidence{AssetID: asset, StartMS: startMS, EndMS: endMS}
	var start sql.NullInt64
	err := x.QueryRowContext(ctx, "SELECT c.name,a.start_at FROM media_assets a JOIN cameras c ON c.id=a.camera_id WHERE a.id=?", asset).Scan(&e.CameraName, &start)
	if start.Valid {
		e.Time = c.At(start.Int64 + startMS)
	}
	return e, err
}

// LastSeen lists every enrolled identity; one never seen is explicitly unknown.
func (c *Core) LastSeen(ctx context.Context) ([]Belief, error) {
	out := []Belief{}
	type ref struct {
		AssetID string `json:"asset_id"`
		StartMS int64  `json:"start_ms"`
		EndMS   int64  `json:"end_ms"`
	}
	refs := map[int][]ref{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		b := Belief{Status: "unknown", Value: "unknown", Basis: "unknown", Evidence: []Evidence{}}
		var cam, loc, basis, support sql.NullString
		var conf sql.NullFloat64
		var at, expires sql.NullInt64
		if err := r.Scan(&b.EntityID, &b.Name, &cam, &loc, &conf, &basis, &at, &expires, &support); err != nil {
			return err
		}
		if at.Valid {
			b.Location, b.ObservedAt = &loc.String, c.atPtr(at)
			if cam.Valid { // a stated location has no camera
				b.CameraName = &cam.String
			}
			b.Confidence, b.Basis, b.at = conf.Float64, basis.String, at.Int64
			b.Value, b.Status = cmpOr(loc.String, cam.String), "current"
			if expires.Int64 < c.now() {
				b.Status = "stale"
			}
			var s []ref
			if err := json.Unmarshal([]byte(support.String), &s); err != nil {
				return err
			}
			refs[len(out)] = s
		}
		out = append(out, b)
		return nil
	}, `SELECT e.id,e.name,c.name,COALESCE(json_extract(b.value,'$.location'),c.location),b.confidence,b.basis,b.observed_at,b.expires_at,b.support FROM entities e
		LEFT JOIN beliefs b ON b.prop='last_seen' AND b.subject=e.id
		LEFT JOIN cameras c ON c.id=json_extract(b.value,'$.camera_id')
		WHERE e.status='active' ORDER BY e.name`)
	if err != nil {
		return nil, err
	}
	for i, s := range refs {
		for _, x := range s {
			ev, err := c.evidenceFor(ctx, c.DB.Read, x.AssetID, x.StartMS, x.EndMS)
			if err != nil {
				return nil, err
			}
			out[i].Evidence = append(out[i].Evidence, ev)
		}
	}
	return out, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type Item struct {
	Name     string `json:"name"`
	Quantity string `json:"quantity_text,omitempty"`
}

type Note struct {
	ID         string `json:"id"`
	LogicalID  string `json:"logical_id"`
	Revision   int    `json:"revision"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	Items      []Item `json:"items"`
	OccurredAt string `json:"occurred_at"`
	Author     string `json:"author"`
}

var noteKinds = []string{"note", "bought", "ran_out", "receipt"}

func cleanItems(items []Item) ([]Item, error) {
	out := []Item{}
	for _, i := range items {
		i.Name = strings.ToLower(strings.TrimSpace(i.Name))
		if i.Name == "" {
			continue
		}
		if len(i.Name) > 80 || len(i.Quantity) > 40 || len(out) >= 200 {
			return nil, invalid("too many or too long items")
		}
		out = append(out, i)
	}
	return out, nil
}

// AddNote stores what a person said or bought as evidence of that assertion.
func (c *Core) AddNote(ctx context.Context, userID, kind, text string, occurred *time.Time, items []Item) (string, error) {
	text = strings.TrimSpace(text)
	items, err := cleanItems(items)
	if err != nil {
		return "", err
	}
	if !slices.Contains(noteKinds, kind) || len(text) > 4000 || (text == "" && len(items) == 0) {
		return "", invalid("kind and text or items are required")
	}
	at := c.now()
	if occurred != nil {
		at = occurred.UnixMilli()
	}
	id := NewID()
	return id, c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, "INSERT INTO user_notes(id,logical_id,author_id,kind,text,items,occurred_at,created_at) VALUES(?,?,?,?,?,?,?,?)",
			id, id, userID, kind, text, js(items), at, c.now())
	})
}

// ReviseNote adds a new revision; the earlier wording is kept.
func (c *Core) ReviseNote(ctx context.Context, userID, id, text string, items []Item) (string, error) {
	items, err := cleanItems(items)
	if err != nil {
		return "", err
	}
	if len(text) > 4000 {
		return "", invalid("text too long")
	}
	next := NewID()
	return next, c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, `INSERT INTO user_notes(id,logical_id,revision,author_id,kind,text,items,occurred_at,created_at)
			SELECT ?,logical_id,revision+1,?,kind,?,?,occurred_at,? FROM user_notes WHERE id=? AND current=1`,
			next, userID, strings.TrimSpace(text), js(items), c.now(), id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrConflict
		}
		return exec(ctx, t, "UPDATE user_notes SET current=0 WHERE id=?", id)
	})
}

// Notes returns the current revision of every note, newest first.
func (c *Core) Notes(ctx context.Context, limit int) ([]Note, error) {
	out := []Note{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var n Note
		var items string
		var at int64
		if err := r.Scan(&n.ID, &n.LogicalID, &n.Revision, &n.Kind, &n.Text, &items, &at, &n.Author); err != nil {
			return err
		}
		n.OccurredAt = c.At(at)
		if err := json.Unmarshal([]byte(items), &n.Items); err != nil {
			return err
		}
		out = append(out, n)
		return nil
	}, `SELECT n.id,n.logical_id,n.revision,n.kind,n.text,n.items,n.occurred_at,u.name FROM user_notes n JOIN users u ON u.id=n.author_id
		WHERE n.current=1 ORDER BY n.occurred_at DESC LIMIT ?`, limit)
	return out, err
}

type Supply struct {
	Name        string   `json:"name"`
	Status      string   `json:"status"` // likely_available | likely_low | unknown
	Basis       string   `json:"basis"`
	Since       string   `json:"since"`
	NoteIDs     []string `json:"note_ids"`
	Explanation string   `json:"explanation"`
}

// supplyFresh is how long a purchase keeps suggesting availability.
const supplyFresh = 14 * 24 * time.Hour

// Supplies derives availability from what people recorded. There are no
// quantities: nothing here can count what is in a cupboard.
func (c *Core) Supplies(ctx context.Context) ([]Supply, error) {
	type ev struct {
		kind, note string
		at         int64
	}
	latest := map[string]ev{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var e ev
		var items string
		if err := r.Scan(&e.note, &e.kind, &items, &e.at); err != nil {
			return err
		}
		var list []Item
		if err := json.Unmarshal([]byte(items), &list); err != nil {
			return err
		}
		for _, i := range list {
			latest[i.Name] = e
		}
		return nil
	}, "SELECT id,kind,items,occurred_at FROM user_notes WHERE current=1 AND kind IN ('bought','ran_out','receipt') ORDER BY occurred_at,created_at")
	if err != nil {
		return nil, err
	}
	out := []Supply{}
	for name, e := range latest {
		s := Supply{Name: name, Basis: "user_said", Since: c.At(e.at), NoteIDs: []string{e.note}}
		switch {
		case e.kind == "ran_out":
			s.Status, s.Explanation = "likely_low", "reported as run out; no later purchase recorded"
		case c.now()-e.at > supplyFresh.Milliseconds():
			s.Status, s.Basis, s.Explanation = "unknown", "unknown", "bought long ago; consumption is not observed"
		default:
			s.Status, s.Basis, s.Explanation = "likely_available", "inferred", "recorded as bought recently; consumption is not observed"
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
