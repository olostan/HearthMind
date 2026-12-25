package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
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
	var manual int
	if err := t.QueryRowContext(ctx, "SELECT count(*) FROM identity_hypotheses WHERE track_id=? AND status='current' AND method='correction'", trackID).Scan(&manual); err != nil {
		return err
	}
	if manual > 0 {
		return nil
	}
	var category string
	if err := t.QueryRowContext(ctx, "SELECT COALESCE(corrected_category,category) FROM tracks WHERE id=?", trackID).Scan(&category); err != nil {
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
	best := map[string]cand{}
	for _, m := range mine {
		err := each(ctx, t, func(r *sql.Rows) error {
			var id, kind string
			var b []byte
			if err := r.Scan(&id, &kind, &b); err != nil {
				return err
			}
			if !compatible(kind, m.kind, category) {
				return nil
			}
			if s := cosine(m.vec, decodeVec(b)); s > best[id+"/"+m.kind].score {
				best[id+"/"+m.kind] = cand{id, m.kind, s}
			}
			return nil
		}, `SELECT e.id,e.kind,s.vec FROM identity_samples s JOIN entities e ON e.id=s.entity_id
			WHERE e.status='active' AND e.no_identify=0 AND s.kind=? AND s.model_rev=? AND s.track_id<>?
			AND NOT EXISTS(SELECT 1 FROM identity_hypotheses h WHERE h.track_id=? AND h.entity_id=e.id AND h.status='rejected')`,
			m.kind, m.rev, trackID, trackID)
		if err != nil {
			return err
		}
	}
	// Face beats appearance; scores of different kinds are not comparable.
	var list []cand
	for _, kind := range []string{"face", "pet", "body"} {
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
	if err := exec(ctx, t, "UPDATE identity_hypotheses SET status='superseded' WHERE track_id=? AND status='current'", trackID); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	th := c.Cfg.Identity
	likely, possible := th.LikelyBody, th.PossibleBody
	if list[0].kind == "face" {
		likely, possible = th.LikelyFace, th.PossibleFace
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
		// Clothing-based appearance of a person never exceeds "possible".
		if i == 0 && v.score >= likely && margin >= th.Margin && v.kind != "body" {
			certainty = "likely"
		}
		if err := exec(ctx, t, "INSERT INTO identity_hypotheses(id,track_id,entity_id,score,certainty,method,created_at) VALUES(?,?,?,?,?,?,?)",
			NewID(), trackID, v.entity, v.score, certainty, v.kind, c.now()); err != nil {
			return err
		}
	}
	return nil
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
		if err := c.match(ctx, t, id); err != nil {
			return err
		}
	}
	return nil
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
	id := NewID()
	var assetID string
	err := c.tx(ctx, func(t *sql.Tx) error {
		var revision int
		var camID, category, runID string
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
		// New samples may change who other recent unknown tracks look like.
		var others []string
		if err := each(ctx, t, func(r *sql.Rows) error {
			var s string
			err := r.Scan(&s)
			others = append(others, s)
			return err
		}, "SELECT DISTINCT track_id FROM track_embeddings WHERE track_id<>? AND created_at>=? LIMIT 500", in.TrackID, c.now()-7*86_400_000); err != nil {
			return err
		}
		for _, o := range others {
			if err := c.match(ctx, t, o); err != nil {
				return err
			}
		}
		return c.emit(ctx, t, "asset.updated", assetID, camID)
	})
	if err != nil {
		return "", err
	}
	return id, c.Reproject(ctx, assetID)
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
