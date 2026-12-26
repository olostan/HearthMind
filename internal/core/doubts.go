package core

// Labels are what recognition learns from, and naming many pictures at once
// lets a wrong one through. These are the labels worth a second look.

import (
	"context"
	"database/sql"
	"errors"
	"hash/fnv"
	"io"
	"slices"
	"sort"
)

const (
	doubtFolds = 5
	// doubtProbability is how sure the classifier, taught without this label,
	// must be that it is somebody else.
	doubtProbability = 0.8
	doubtLimit       = 100
)

type confirmedSight struct {
	sample
	name string
	g    glimpse
}

// Doubts lists confirmed sightings that either look strongly like somebody else
// to a classifier taught without them, or put one person in two places at once.
// Confirming the same name again settles it.
func (c *Core) Doubts(ctx context.Context) ([]ReviewItem, error) {
	var all []confirmedSight
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var l confirmedSight
		var b []byte
		var boxes string
		var start, end int64
		if err := r.Scan(&l.entity, &l.name, &l.entityKind, &l.track, &l.g.asset, &l.at, &start, &end, &boxes, &l.rev, &b); err != nil {
			return err
		}
		l.kind, l.vec = "body", decodeVec(b)
		l.g.start, l.g.end = start, end
		if err := unjs(boxes, &l.g.boxes); err != nil {
			return err
		}
		all = append(all, l)
		return nil
	}, `SELECT e.id,e.name,e.kind,k.id,a.id,COALESCE(a.start_at,0),k.start_ms,k.end_ms,k.boxes,v.model_rev,v.vec
		FROM identity_hypotheses h JOIN entities e ON e.id=h.entity_id AND e.status='active' AND e.no_identify=0 AND e.kind<>'pet'
		JOIN tracks k ON k.id=h.track_id JOIN processor_runs r ON r.id=k.run_id AND r.status='current'
		JOIN media_assets a ON a.id=k.asset_id AND a.state='available'
		JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1 AND c.p_analysis=1
		JOIN track_embeddings v ON v.track_id=k.id AND v.kind='body'
		WHERE h.status='current' AND h.method='correction'
		-- Somebody who said the same name twice has looked.
		AND NOT EXISTS(SELECT 1 FROM identity_hypotheses o WHERE o.track_id=k.id AND o.entity_id=e.id AND o.method='correction' AND o.status='superseded')
		ORDER BY k.id`)
	if err != nil {
		return nil, err
	}

	// Training takes seconds, so the answer is kept until the labels change.
	h := fnv.New64a()
	for _, l := range all {
		_, _ = io.WriteString(h, l.track+l.entity+l.rev)
	}
	c.doubtMu.Lock()
	defer c.doubtMu.Unlock()
	if key := h.Sum64(); c.doubtKey != key || c.doubts == nil {
		out, err := c.findDoubts(ctx, all)
		if err != nil {
			return nil, err
		}
		c.doubts, c.doubtKey = out, key
	}
	return slices.Clone(c.doubts), nil
}

func (c *Core) findDoubts(ctx context.Context, all []confirmedSight) ([]ReviewItem, error) {
	// Whole ten-minute moments are held out together: near-identical pictures
	// would otherwise vouch for each other.
	fold := func(l confirmedSight) int {
		h := fnv.New32a()
		_, _ = io.WriteString(h, string(rune(l.at/600_000%1_000_000)))
		return int(h.Sum32() % doubtFolds)
	}
	type doubt struct {
		l      confirmedSight
		entity string // who it looks like
		p      float64
	}
	found := map[string]doubt{}
	own := map[string]float64{} // how much each label is believed
	names := map[string]string{}
	for _, l := range all {
		names[l.entity] = l.name
	}
	revs := map[string]bool{}
	for _, l := range all {
		revs[l.rev] = true
	}
	for rev := range revs {
		for f := range doubtFolds {
			var train []sample
			for _, l := range all {
				if l.rev == rev && fold(l) != f {
					train = append(train, l.sample)
				}
			}
			m := trainClassifier(train, rev, nil)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if m == nil {
				continue
			}
			for _, l := range all {
				if l.rev != rev || fold(l) != f {
					continue
				}
				p := m.probabilities(l.vec)
				if p == nil {
					continue
				}
				best := 0
				for i := range p {
					if p[i] > p[best] {
						best = i
					}
					if m.classes[i] == l.entity {
						own[l.track] = p[i]
					}
				}
				if m.classes[best] != l.entity && p[best] >= doubtProbability {
					found[l.track] = doubt{l, m.classes[best], p[best]}
				}
			}
		}
	}
	// Two places at once: at least one of the two is wrong. Ask about the one
	// believed less.
	byAsset := map[string][]confirmedSight{}
	for _, l := range all {
		byAsset[l.g.asset] = append(byAsset[l.g.asset], l)
	}
	for _, list := range byAsset {
		for i, a := range list {
			for _, b := range list[i+1:] {
				if a.entity != b.entity || !beside(a.g, b.g) {
					continue
				}
				if own[b.track] < own[a.track] {
					a = b
				}
				if _, ok := found[a.track]; !ok {
					found[a.track] = doubt{l: a, p: 1 - own[a.track]}
				}
			}
		}
	}

	list := make([]doubt, 0, len(found))
	for _, d := range found {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].p != list[j].p {
			return list[i].p > list[j].p
		}
		return list[i].l.track < list[j].l.track
	})
	out := []ReviewItem{}
	for _, d := range list {
		if len(out) == doubtLimit {
			break
		}
		v := ReviewItem{TrackID: d.l.track, AssetID: d.l.g.asset, Labelled: d.l.name, Visit: d.l.track, Candidates: []IdentityRef{}}
		var start sql.NullInt64
		if err := c.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(k.corrected_category,k.category),a.start_at,c.name FROM tracks k
			JOIN media_assets a ON a.id=k.asset_id JOIN cameras c ON c.id=a.camera_id WHERE k.id=?`, d.l.track).Scan(&v.Category, &start, &v.CameraName); err != nil {
			return nil, err
		}
		v.Start = c.atPtr(start)
		if d.entity != "" {
			id, name := d.entity, names[d.entity]
			v.Candidates = []IdentityRef{{EntityID: &id, Name: &name, Confidence: d.p, Certainty: "possible"}}
		}
		p, _, _, err := c.picture(ctx, d.l.track)
		if errors.Is(err, ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		v.Picture = &p
		out = append(out, v)
	}
	return out, nil
}
