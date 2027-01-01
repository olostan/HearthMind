package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/olostan/HearthMind/internal/config"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

type Entity struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
	Samples int      `json:"samples"`
}

type IdentityRef struct {
	EntityID   *string `json:"entity_id"`
	Name       *string `json:"name"`
	Confidence float64 `json:"confidence"`
	Certainty  string  `json:"certainty"`
}

// Entities lists enrolled, not forgotten, identities.
func (c *Core) Entities(ctx context.Context) ([]Entity, error) {
	out := []Entity{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var e Entity
		var aliases string
		if err := r.Scan(&e.ID, &e.Kind, &e.Name, &aliases, &e.Samples); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(aliases), &e.Aliases); err != nil {
			return err
		}
		out = append(out, e)
		return nil
	}, `SELECT e.id,e.kind,e.name,e.aliases,(SELECT count(*) FROM identity_samples s WHERE s.entity_id=e.id)
		FROM entities e WHERE e.status='active' ORDER BY e.name`)
	return out, err
}

// CreateEntity is the explicit enrollment step. Nothing creates entities on its own.
func (c *Core) CreateEntity(ctx context.Context, actor, kind, name string, aliases []string) (Entity, error) {
	name = strings.TrimSpace(name)
	if !slices.Contains([]string{"person", "pet", "visitor"}, kind) || name == "" || len(name) > 80 || len(aliases) > 20 {
		return Entity{}, invalid("kind person|pet|visitor and a name are required")
	}
	if aliases == nil {
		aliases = []string{}
	}
	e := Entity{ID: NewID(), Kind: kind, Name: name, Aliases: aliases}
	err := c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "INSERT INTO entities(id,kind,name,aliases,created_at) VALUES(?,?,?,?,?)", e.ID, kind, name, js(aliases), c.now()); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "entity.enroll", map[string]any{"entity": e.ID, "kind": kind})
	})
	return e, err
}

func compatible(entityKind, embeddingKind, category string) bool {
	switch embeddingKind {
	case "face", "body":
		return entityKind != "pet" && category == "person"
	case "pet":
		return entityKind == "pet" && (category == "cat" || category == "dog")
	}
	return false
}

// match proposes an identity for one track from the enrolled samples. It never
// says "confirmed", keeps unknown as an answer, and requires a margin over the
// second candidate.
func (c *Core) match(ctx context.Context, t q, trackID string) error {
	samples, err := enrolled(ctx, t)
	if err != nil {
		return err
	}
	return c.matchAgainst(ctx, t, trackID, samples)
}

type sample struct {
	entity, entityKind, kind, rev, track string
	vec                                  []float32
	at                                   int64 // when its clip started; 0 if unknown
}

// enrolled is everything a track may be compared with: what people named, and
// the appearance of tracks already recognised by face. The second lets one clear
// face carry a person through the hours in which they wear the same clothes. It
// never goes further: an appearance match is not itself a source.
func enrolled(ctx context.Context, t q) ([]sample, error) {
	var out []sample
	err := each(ctx, t, func(r *sql.Rows) error {
		var s sample
		var b []byte
		err := r.Scan(&s.entity, &s.entityKind, &s.kind, &s.rev, &s.track, &b, &s.at)
		s.vec = decodeVec(b)
		out = append(out, s)
		return err
	}, `SELECT e.id,e.kind,s.kind,s.model_rev,s.track_id,s.vec,COALESCE(a.start_at,0)
		FROM identity_samples s JOIN entities e ON e.id=s.entity_id
		JOIN tracks k ON k.id=s.track_id JOIN media_assets a ON a.id=k.asset_id
		WHERE e.status='active' AND e.no_identify=0
		UNION ALL
		SELECT e.id,e.kind,v.kind,v.model_rev,v.track_id,v.vec,COALESCE(a.start_at,0)
		FROM identity_hypotheses h JOIN entities e ON e.id=h.entity_id
		JOIN track_embeddings v ON v.track_id=h.track_id AND v.kind='body'
		JOIN tracks k ON k.id=h.track_id JOIN processor_runs r ON r.id=k.run_id AND r.status='current'
		JOIN media_assets a ON a.id=k.asset_id JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1
		WHERE h.status='current' AND h.method='face' AND h.certainty='likely'
		AND e.status='active' AND e.no_identify=0`)
	return out, err
}

// recheck re-evaluates tracks of clips started in [from, to] that were seen in
// the last week. Faces go first, so that they can carry the rest.
func (c *Core) recheck(ctx context.Context, t q, from, to int64) error {
	if c.Deferred {
		return c.queueRecheck(ctx, t, lookAgain{from, to, true})
	}
	return c.recheckSeen(ctx, t, c.now()-7*86_400_000, from, to)
}

// Rematch reconsiders every sighting, however long ago it was seen, for after
// the recognition models or the labels changed as a whole.
func (c *Core) Rematch(ctx context.Context) error {
	if err := c.tx(ctx, func(t *sql.Tx) error { return c.recheckSeen(ctx, t, 0, 0, math.MaxInt64) }); err != nil {
		return err
	}
	return c.RebuildAll(ctx)
}

func (c *Core) recheckSeen(ctx context.Context, t q, since, from, to int64) error {
	var faces, others []string
	if err := each(ctx, t, func(r *sql.Rows) error {
		var s string
		var face bool
		err := r.Scan(&s, &face)
		if face {
			faces = append(faces, s)
		} else {
			others = append(others, s)
		}
		return err
	}, `SELECT v.track_id,max(v.kind='face') FROM track_embeddings v JOIN tracks k ON k.id=v.track_id
		JOIN media_assets a ON a.id=k.asset_id
		WHERE v.created_at>=? AND COALESCE(a.start_at,0) BETWEEN ? AND ? GROUP BY v.track_id`,
		since, from, to); err != nil {
		return err
	}
	for _, ids := range [][]string{faces, others} {
		samples, err := enrolled(ctx, t)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := c.matchAgainst(ctx, t, id, samples); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Core) matchAgainst(ctx context.Context, t q, trackID string, samples []sample) error {
	var manual int
	if err := t.QueryRowContext(ctx, "SELECT count(*) FROM identity_hypotheses WHERE track_id=? AND status='current' AND method='correction'", trackID).Scan(&manual); err != nil {
		return err
	}
	if manual > 0 {
		return nil
	}
	var category string
	var at int64
	if err := t.QueryRowContext(ctx, `SELECT COALESCE(k.corrected_category,k.category),COALESCE(a.start_at,0) FROM tracks k
		JOIN media_assets a ON a.id=k.asset_id WHERE k.id=?`, trackID).Scan(&category, &at); err != nil {
		return err
	}
	type emb struct {
		kind, rev string
		vec       []float32
	}
	var mine []emb
	err := each(ctx, t, func(r *sql.Rows) error {
		var e emb
		var b []byte
		err := r.Scan(&e.kind, &e.rev, &b)
		e.vec = decodeVec(b)
		mine = append(mine, e)
		return err
	}, "SELECT kind,model_rev,vec FROM track_embeddings WHERE track_id=?", trackID)
	if err != nil {
		return err
	}
	type cand struct {
		entity, kind string
		score        float64
	}
	rejected := map[string]bool{}
	if err := each(ctx, t, func(r *sql.Rows) error {
		var id sql.NullString
		err := r.Scan(&id)
		rejected[id.String] = true
		return err
	}, "SELECT entity_id FROM identity_hypotheses WHERE track_id=? AND status='rejected'", trackID); err != nil {
		return err
	}
	best := map[string]cand{}
	for _, e := range mine {
		for _, s := range samples {
			if s.kind != e.kind || s.rev != e.rev || s.track == trackID || rejected[s.entity] || !compatible(s.entityKind, e.kind, category) {
				continue
			}
			// Clothes say who someone is only for as long as they are worn.
			if e.kind == "body" && (at == 0 || s.at == 0 || max(at, s.at)-min(at, s.at) > int64(c.Cfg.Identity.BodyHours*3_600_000)) {
				continue
			}
			key := s.entity + "/" + e.kind
			if v := cosine(e.vec, s.vec); v > best[key].score {
				best[key] = cand{s.entity, e.kind, v}
			}
		}
	}
	// Where enough has been labelled, a classifier replaces the comparison of
	// appearances: its scores are probabilities over the people it knows.
	classified := false
	if category == "person" {
		for _, e := range mine {
			if e.kind != "body" {
				continue
			}
			m := c.classifierFor(samples, e.rev)
			if p := m.probabilities(e.vec); p != nil {
				for key := range best {
					if best[key].kind == "body" {
						delete(best, key)
					}
				}
				// The model may be older than the samples: nobody who has
				// since been forgotten or renamed away may come back.
				present := map[string]bool{}
				for _, s := range samples {
					present[s.entity] = true
				}
				for i, id := range m.classes {
					if !rejected[id] && present[id] {
						best[id+"/body"] = cand{id, "body", p[i]}
					}
				}
				classified = true
			}
		}
	}
	// A clear face decides. Otherwise the classifier does, because a weak face
	// says less than clothing and shape. Scores of different kinds are not
	// comparable.
	var list []cand
	order := []string{"face", "pet", "body"}
	clearFace := false
	for _, v := range best {
		clearFace = clearFace || v.kind == "face" && v.score >= c.Cfg.Identity.LikelyFace
	}
	if classified && !clearFace {
		order = []string{"body"}
	}
	for _, kind := range order {
		for _, v := range best {
			if v.kind == kind {
				list = append(list, v)
			}
		}
		if len(list) > 0 {
			break
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].score > list[j].score })
	var next []hypothesis
	if len(list) > 0 {
		th := c.Cfg.Identity
		possible := th.PossibleBody
		if list[0].kind == "face" {
			possible = th.PossibleFace
		} else if classified {
			possible = possibleProbability
		}
		margin := 1.0
		if len(list) > 1 {
			margin = list[0].score - list[1].score
		}
		for i, v := range list {
			if i >= 3 || v.score < possible {
				break
			}
			certainty := "possible"
			// Similarity alone never names anybody by their appearance, and two
			// cats of one breed look too alike for any of this.
			sure := v.kind == "face" || v.kind == "body" && classified
			if i == 0 && sure && named(th, v.kind, v.score, margin, len(list)) {
				taken, err := c.takenBeside(ctx, t, trackID, v.entity)
				if err != nil {
					return err
				}
				if !taken {
					certainty = "likely"
				}
			}
			next = append(next, hypothesis{v.entity, certainty, v.kind, v.score})
		}
	}
	var current []hypothesis
	if err := each(ctx, t, func(r *sql.Rows) error {
		var h hypothesis
		var id sql.NullString
		err := r.Scan(&id, &h.certainty, &h.method, &h.score)
		h.entity = id.String
		current = append(current, h)
		return err
	}, "SELECT entity_id,certainty,method,score FROM identity_hypotheses WHERE track_id=? AND status='current' ORDER BY score DESC", trackID); err != nil {
		return err
	}
	// Unchanged suggestions are not rewritten, so re-checking does not grow
	// history. A retrained classifier moves every score a little.
	if slices.EqualFunc(current, next, func(a, b hypothesis) bool {
		return a.entity == b.entity && a.certainty == b.certainty && a.method == b.method && math.Abs(a.score-b.score) < 0.05
	}) {
		return nil
	}
	if err := exec(ctx, t, "UPDATE identity_hypotheses SET status='superseded' WHERE track_id=? AND status='current'", trackID); err != nil {
		return err
	}
	for _, h := range next {
		if err := exec(ctx, t, "INSERT INTO identity_hypotheses(id,track_id,entity_id,score,certainty,method,created_at) VALUES(?,?,?,?,?,?,?)",
			NewID(), trackID, h.entity, h.score, h.certainty, h.method, c.now()); err != nil {
			return err
		}
	}
	return nil
}

// named reports whether the best match is strong enough to use the name without
// asking. Clothing and shape need much more than a face, and somebody else to
// have been compared against: a lone candidate has no rival to be mistaken for.
func named(th config.Identity, kind string, score, margin float64, candidates int) bool {
	switch kind {
	case "face":
		return score >= th.LikelyFace && margin >= th.Margin
	case "body":
		return candidates > 1 && score >= th.AutoBody && margin >= th.AutoMargin
	}
	return score >= th.LikelyBody && margin >= th.Margin
}

// takenBeside reports that somebody else on screen at the same moment already
// has this name: nobody is in two places.
func (c *Core) takenBeside(ctx context.Context, t q, trackID, entity string) (bool, error) {
	load := func(r *sql.Rows) (glimpse, error) {
		var g glimpse
		var boxes string
		if err := r.Scan(&g.asset, &g.start, &g.end, &boxes); err != nil {
			return g, err
		}
		return g, unjs(boxes, &g.boxes)
	}
	var mine glimpse
	var others []glimpse
	if err := each(ctx, t, func(r *sql.Rows) (err error) {
		mine, err = load(r)
		return err
	}, "SELECT asset_id,start_ms,end_ms,boxes FROM tracks WHERE id=?", trackID); err != nil {
		return false, err
	}
	if err := each(ctx, t, func(r *sql.Rows) error {
		g, err := load(r)
		others = append(others, g)
		return err
	}, `SELECT k.asset_id,k.start_ms,k.end_ms,k.boxes FROM identity_hypotheses h JOIN tracks k ON k.id=h.track_id
		JOIN processor_runs r ON r.id=k.run_id AND r.status='current'
		WHERE h.status='current' AND h.entity_id=? AND h.certainty IN ('confirmed','likely') AND k.id<>? AND k.asset_id=?`,
		entity, trackID, mine.asset); err != nil {
		return false, err
	}
	return slices.ContainsFunc(others, func(o glimpse) bool { return beside(mine, o) }), nil
}

type hypothesis struct {
	entity, certainty, method string
	score                     float64
}

func (c *Core) applyIdentify(ctx context.Context, t q, l leased, runID string, r *IdentifyResult) error {
	tracks := map[string]bool{}
	for _, e := range r.Embeddings {
		var n int
		if err := t.QueryRowContext(ctx, "SELECT count(*) FROM tracks WHERE id=? AND asset_id=?", e.TrackID, l.assetID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return invalid("embedding for a track of another clip")
		}
		if !tracks[e.TrackID] {
			tracks[e.TrackID] = true
			if err := exec(ctx, t, "DELETE FROM track_embeddings WHERE track_id=?", e.TrackID); err != nil {
				return err
			}
		}
		if err := exec(ctx, t, "INSERT INTO track_embeddings(id,run_id,track_id,kind,model_rev,quality,vec,created_at) VALUES(?,?,?,?,?,?,?,?)",
			NewID(), runID, e.TrackID, e.Kind, e.ModelRev, e.Quality, encodeVec(e.Vector), c.now()); err != nil {
			return err
		}
	}
	for id := range tracks {
		// What somebody already said about this track is learned from its new
		// vectors, for instance once a "person" turned out to be a cat.
		if err := exec(ctx, t, `INSERT INTO identity_samples(id,entity_id,track_id,kind,model_rev,vec,created_at)
			SELECT lower(hex(randomblob(16))),h.entity_id,v.track_id,v.kind,v.model_rev,v.vec,? FROM identity_hypotheses h
			JOIN entities e ON e.id=h.entity_id AND e.status='active' AND e.no_identify=0
			JOIN track_embeddings v ON v.track_id=h.track_id
			WHERE h.track_id=? AND h.status='current' AND h.method='correction'
			AND NOT EXISTS(SELECT 1 FROM identity_samples s WHERE s.track_id=v.track_id AND s.kind=v.kind AND s.model_rev=v.model_rev)`,
			c.now(), id); err != nil {
			return err
		}
	}
	// Loaded once for the whole clip, after all of its labels were learned.
	samples, err := enrolled(ctx, t)
	if err != nil {
		return err
	}
	for id := range tracks {
		if err := c.matchAgainst(ctx, t, id, samples); err != nil {
			return err
		}
	}
	// A face recognised here can explain appearances around the same time.
	var faces int
	var at int64
	if err := t.QueryRowContext(ctx, `SELECT COALESCE(a.start_at,0),(SELECT count(*) FROM identity_hypotheses h JOIN tracks k ON k.id=h.track_id
		WHERE k.asset_id=a.id AND h.status='current' AND h.method='face' AND h.certainty='likely')
		FROM media_assets a WHERE a.id=?`, l.assetID).Scan(&at, &faces); err != nil {
		return err
	}
	if faces == 0 || at == 0 {
		return nil
	}
	window := int64(c.Cfg.Identity.BodyHours * 3_600_000)
	if c.Deferred {
		// A face seen nearby can only add a name where there is none yet.
		return c.queueRecheck(ctx, t, lookAgain{at - window, at + window, false})
	}
	return c.recheck(ctx, t, at-window, at+window)
}

// identities returns what may currently be said about who a track is.
func (c *Core) identities(ctx context.Context, x q, trackID string) ([]IdentityRef, error) {
	out := []IdentityRef{}
	err := each(ctx, x, func(r *sql.Rows) error {
		var ref IdentityRef
		var id, name sql.NullString
		if err := r.Scan(&id, &name, &ref.Confidence, &ref.Certainty); err != nil {
			return err
		}
		if id.Valid {
			ref.EntityID, ref.Name = &id.String, &name.String
		}
		out = append(out, ref)
		return nil
	}, `SELECT e.id,e.name,h.score,h.certainty FROM identity_hypotheses h
		LEFT JOIN entities e ON e.id=h.entity_id AND e.status='active'
		WHERE h.track_id=? AND h.status='current' ORDER BY h.score DESC`, trackID)
	return out, err
}

type Correction struct {
	Type             string  `json:"type"` // identity | category | reject_identity
	TrackID          string  `json:"track_id"`
	EntityID         *string `json:"entity_id"`
	Category         string  `json:"category"`
	ExpectedRevision *int    `json:"expected_revision"`
}

// Correct records an authorised correction as a new revision. The detector's
// output and the evidence stay untouched; dependants are recomputed.
func (c *Core) Correct(ctx context.Context, userID string, in Correction) (string, error) {
	ids, err := c.correctAll(ctx, userID, []Correction{in})
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

// NameTracks gives several tracks the same answer (nil means "unknown").
func (c *Core) NameTracks(ctx context.Context, userID string, trackIDs []string, entityID *string) error {
	if len(trackIDs) == 0 || len(trackIDs) > 200 {
		return invalid("between 1 and 200 tracks")
	}
	in := make([]Correction, len(trackIDs))
	for i, id := range trackIDs {
		in[i] = Correction{Type: "identity", TrackID: id, EntityID: entityID}
	}
	_, err := c.correctAll(ctx, userID, in)
	return err
}

// Recategorise corrects what several tracks are, for example a child the
// detector took for a dog.
func (c *Core) Recategorise(ctx context.Context, userID string, trackIDs []string, category string) error {
	if len(trackIDs) == 0 || len(trackIDs) > 200 {
		return invalid("between 1 and 200 tracks")
	}
	in := make([]Correction, len(trackIDs))
	for i, id := range trackIDs {
		in[i] = Correction{Type: "category", TrackID: id, Category: category}
	}
	_, err := c.correctAll(ctx, userID, in)
	return err
}

func (c *Core) correctAll(ctx context.Context, userID string, in []Correction) ([]string, error) {
	var ids []string
	assets := map[string]string{} // asset -> camera
	err := c.tx(ctx, func(t *sql.Tx) error {
		for _, one := range in {
			id, assetID, camID, err := c.correct(ctx, t, userID, one)
			if err != nil {
				return err
			}
			ids = append(ids, id)
			assets[assetID] = camID
		}
		// New samples may change who other recent unknown tracks look like.
		if err := c.recheck(ctx, t, 0, math.MaxInt64); err != nil {
			return err
		}
		for assetID, camID := range assets {
			if err := c.emit(ctx, t, "asset.updated", assetID, camID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	recategorised := slices.ContainsFunc(in, func(one Correction) bool { return one.Type == "category" })
	for assetID := range assets {
		if err := c.Reproject(ctx, assetID); err != nil {
			return nil, err
		}
		// A person is recognised from other things than a pet, so look again.
		if recategorised {
			// Separately: a camera may allow one and not the other.
			for _, processor := range []string{"identify", "describe"} {
				if err := c.Reprocess(ctx, userID, assetID, []string{processor}); err != nil &&
					!errors.Is(err, ErrForbidden) && !errors.Is(err, ErrConflict) {
					return nil, err
				}
			}
		}
	}
	return ids, nil
}

func (c *Core) correct(ctx context.Context, t q, userID string, in Correction) (id, assetID, camID string, _ error) {
	id = NewID()
	fail := func(err error) (string, string, string, error) { return "", "", "", err }
	err := func() error {
		var revision int
		var category, runID string
		err := t.QueryRowContext(ctx, `SELECT t.revision,t.asset_id,a.camera_id,COALESCE(t.corrected_category,t.category),t.run_id
			FROM tracks t JOIN media_assets a ON a.id=t.asset_id JOIN processor_runs r ON r.id=t.run_id
			WHERE t.id=? AND r.status='current'`, in.TrackID).Scan(&revision, &assetID, &camID, &category, &runID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if in.ExpectedRevision != nil && *in.ExpectedRevision != revision {
			return ErrConflict
		}
		cam, err := camera(ctx, t, camID)
		if err != nil {
			return err
		}
		switch in.Type {
		case "identity":
			certainty := "unknown"
			var kind string
			if in.EntityID != nil {
				err := t.QueryRowContext(ctx, "SELECT kind FROM entities WHERE id=? AND status='active'", *in.EntityID).Scan(&kind)
				if err != nil {
					return ErrNotFound
				}
				pet := category == "cat" || category == "dog"
				if (kind == "pet") != pet || (!pet && category != "person") {
					return invalid("a %s cannot be identified as a %s", category, kind)
				}
				certainty = "confirmed"
			}
			if err := exec(ctx, t, "UPDATE identity_hypotheses SET status='superseded' WHERE track_id=? AND status='current'", in.TrackID); err != nil {
				return err
			}
			if err := exec(ctx, t, "INSERT INTO identity_hypotheses(id,track_id,entity_id,score,certainty,method,created_at) VALUES(?,?,?,1,?,'correction',?)",
				NewID(), in.TrackID, in.EntityID, certainty, c.now()); err != nil {
				return err
			}
			// Whatever this track taught us before no longer holds.
			if err := exec(ctx, t, "DELETE FROM identity_samples WHERE track_id=?", in.TrackID); err != nil {
				return err
			}
			var restricted bool
			if in.EntityID != nil {
				if err := t.QueryRowContext(ctx, "SELECT no_identify FROM entities WHERE id=?", *in.EntityID).Scan(&restricted); err != nil {
					return err
				}
			}
			if in.EntityID != nil && cam.Policy.Identity && !restricted {
				if err := exec(ctx, t, `INSERT INTO identity_samples(id,entity_id,track_id,kind,model_rev,vec,created_at)
					SELECT lower(hex(randomblob(16))),?,track_id,kind,model_rev,vec,? FROM track_embeddings WHERE track_id=?`,
					*in.EntityID, c.now(), in.TrackID); err != nil {
					return err
				}
			}
		case "reject_identity":
			if in.EntityID == nil {
				return invalid("entity_id is required")
			}
			if err := exec(ctx, t, "UPDATE identity_hypotheses SET status='rejected' WHERE track_id=? AND entity_id=? AND status='current'", in.TrackID, *in.EntityID); err != nil {
				return err
			}
			if err := exec(ctx, t, "INSERT INTO identity_hypotheses(id,track_id,entity_id,score,certainty,method,status,created_at) VALUES(?,?,?,0,'unknown','correction','rejected',?)",
				NewID(), in.TrackID, *in.EntityID, c.now()); err != nil {
				return err
			}
			if err := exec(ctx, t, "DELETE FROM identity_samples WHERE track_id=? AND entity_id=?", in.TrackID, *in.EntityID); err != nil {
				return err
			}
		case "category":
			if !slices.Contains(Categories, in.Category) {
				return invalid("unknown category")
			}
			if err := exec(ctx, t, "UPDATE tracks SET corrected_category=? WHERE id=?", in.Category, in.TrackID); err != nil {
				return err
			}
			if err := exec(ctx, t, "UPDATE identity_hypotheses SET status='superseded' WHERE track_id=? AND status='current'", in.TrackID); err != nil {
				return err
			}
			if err := exec(ctx, t, "DELETE FROM identity_samples WHERE track_id=?", in.TrackID); err != nil {
				return err
			}
			cats := map[string]bool{}
			if err := each(ctx, t, func(r *sql.Rows) error {
				var s string
				err := r.Scan(&s)
				cats[s] = true
				return err
			}, "SELECT DISTINCT COALESCE(corrected_category,category) FROM tracks WHERE run_id=?", runID); err != nil {
				return err
			}
			if err := c.indexLabels(ctx, t, assetID, runID, cats); err != nil {
				return err
			}
			// A description written for the wrong class must not stay current.
			if err := exec(ctx, t, "DELETE FROM search_documents WHERE asset_id=? AND source='description'", assetID); err != nil {
				return err
			}
			if err := exec(ctx, t, "UPDATE processor_runs SET status='invalidated' WHERE asset_id=? AND processor='describe' AND status='current'", assetID); err != nil {
				return err
			}
		default:
			return invalid("unknown correction type")
		}
		if err := exec(ctx, t, "UPDATE tracks SET revision=revision+1 WHERE id=?", in.TrackID); err != nil {
			return err
		}
		if err := exec(ctx, t, "INSERT INTO corrections(id,author_id,type,target_type,target_id,expected_revision,payload,created_at) VALUES(?,?,?,'track',?,?,?,?)",
			id, userID, in.Type, in.TrackID, revision, js(in), c.now()); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return fail(err)
	}
	return id, assetID, camID, nil
}

// Forget removes a person's or pet's enrollment, vectors and every link to them,
// and records the revocation so that a restored backup forgets again.
func (c *Core) Forget(ctx context.Context, actor, entityID string) error {
	if err := c.appendLedger("entity", entityID); err != nil {
		return err
	}
	if err := c.forget(ctx, actor, entityID); err != nil {
		return err
	}
	if err := c.RebuildAll(ctx); err != nil {
		return err
	}
	return c.truncateWAL(ctx)
}

func (c *Core) forget(ctx context.Context, actor, entityID string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "UPDATE entities SET status='forgotten', name='', aliases='[]' WHERE id=?", entityID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		for _, stmt := range []string{
			// Vectors of every track linked to them, sample or suggestion.
			`DELETE FROM track_embeddings WHERE track_id IN (SELECT track_id FROM identity_hypotheses WHERE entity_id=?1
				UNION SELECT track_id FROM identity_samples WHERE entity_id=?1)`,
			"DELETE FROM identity_samples WHERE entity_id=?1",
			"DELETE FROM identity_hypotheses WHERE entity_id=?1",
			"DELETE FROM beliefs WHERE subject=?1",
			"DELETE FROM patterns WHERE subject=?1",
			"DELETE FROM insights WHERE subject=?1",
			`UPDATE corrections SET payload='{}' WHERE json_extract(payload,'$.entity_id')=?1`,
			"INSERT OR IGNORE INTO revocations(kind,key,created_at) VALUES('entity',?1,0)",
		} {
			if err := exec(ctx, t, stmt, entityID); err != nil {
				return err
			}
		}
		if err := purgeChat(ctx, t); err != nil {
			return err
		}
		if err := c.emit(ctx, t, "asset.updated", entityID, ""); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "entity.forget", map[string]any{"entity": entityID})
	})
}

// retrainEvery spaces out background retraining while labels keep arriving.
const retrainEvery = time.Minute

// classifierFor returns the classifier for one model revision. Training takes
// seconds and most callers hold the database write lock, so a running service
// trains in the background and uses the previous model meanwhile.
func (c *Core) classifierFor(samples []sample, rev string) *classifier {
	set := prepareTraining(samples, rev)
	if set == nil {
		return nil
	}
	c.trainMu.Lock()
	defer c.trainMu.Unlock()
	// One per revision: while clips are being identified again, vectors of the
	// old and the new model take turns.
	m := c.trained[rev]
	switch {
	case m != nil && m.key == set.key:
	case m == nil || !c.Deferred:
		m = set.fit()
		c.keepClassifier(rev, m)
	case !c.training[rev] && time.Since(c.trainedAt[rev]) >= retrainEvery:
		c.training[rev] = true
		go func() {
			next := set.fit()
			c.trainMu.Lock()
			defer c.trainMu.Unlock()
			c.keepClassifier(rev, next)
			c.training[rev] = false
		}()
	}
	return m
}

// keepClassifier stores a trained model; the caller holds trainMu.
func (c *Core) keepClassifier(rev string, m *classifier) {
	if c.trained == nil {
		c.trained, c.trainedAt, c.training = map[string]*classifier{}, map[string]time.Time{}, map[string]bool{}
	}
	c.trained[rev], c.trainedAt[rev] = m, time.Now()
}

// trainNow brings the classifiers up to date outside any transaction, for after
// a correction: the sightings looked at next should see its effect.
func (c *Core) trainNow(samples []sample) {
	done := map[string]bool{}
	for _, s := range samples {
		if s.kind != "body" || done[s.rev] {
			continue
		}
		done[s.rev] = true
		set := prepareTraining(samples, s.rev)
		if set == nil {
			continue
		}
		c.trainMu.Lock()
		current := c.trained[s.rev]
		c.trainMu.Unlock()
		if current != nil && current.key == set.key {
			continue
		}
		m := set.fit()
		c.trainMu.Lock()
		c.keepClassifier(s.rev, m)
		c.trainMu.Unlock()
	}
}
