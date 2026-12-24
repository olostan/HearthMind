package core

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"time"
)

const episodeMethod = "topology-time-identity/1"

type clip struct {
	id, camera string
	start, end int64
	categories map[string]bool
	named      map[string]bool // confirmed or likely entity ids
}

type edge struct{ min, max int64 }

func intersects(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

// joins decides whether b continues the group ending in a. It prefers splitting
// to wrongly merging: closeness in time alone is never enough across cameras.
func (c *Core) joins(a, b clip, group map[string]bool, topo map[[2]string]edge) (bool, float64) {
	gap := b.start - a.end
	if a.camera == b.camera {
		if gap > c.Cfg.EpisodeGap.Std().Milliseconds() || !(intersects(a.categories, b.categories) || intersects(group, b.named)) {
			return false, 0
		}
		return true, 0.8
	}
	e, ok := topo[[2]string{a.camera, b.camera}]
	if !ok || gap < e.min || gap > e.max {
		return false, 0
	}
	if len(group) > 0 && len(b.named) > 0 && !intersects(group, b.named) {
		return false, 0 // differently identified people stay separate
	}
	if intersects(group, b.named) {
		return true, 0.85
	}
	if a.categories["person"] && b.categories["person"] {
		return true, 0.5
	}
	return false, 0
}

func (c *Core) loadClips(ctx context.Context, x q, from, to int64) ([]clip, error) {
	var clips []clip
	idx := map[string]int{}
	err := each(ctx, x, func(r *sql.Rows) error {
		k := clip{categories: map[string]bool{}, named: map[string]bool{}}
		if err := r.Scan(&k.id, &k.camera, &k.start, &k.end); err != nil {
			return err
		}
		idx[k.id] = len(clips)
		clips = append(clips, k)
		return nil
	}, `SELECT id,camera_id,start_at,start_at+COALESCE(duration_ms,0) FROM media_assets
		WHERE start_at BETWEEN ? AND ? AND state IN ('available','evicted','missing') ORDER BY start_at,id`, from, to)
	if err != nil {
		return nil, err
	}
	err = each(ctx, x, func(r *sql.Rows) error {
		var asset, category string
		var entity sql.NullString
		if err := r.Scan(&asset, &category, &entity); err != nil {
			return err
		}
		if i, ok := idx[asset]; ok {
			clips[i].categories[category] = true
			if entity.Valid {
				clips[i].named[entity.String] = true
			}
		}
		return nil
	}, `SELECT t.asset_id,COALESCE(t.corrected_category,t.category),h.entity_id FROM tracks t
		JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
		JOIN media_assets a ON a.id=t.asset_id
		LEFT JOIN identity_hypotheses h ON h.track_id=t.id AND h.status='current' AND h.certainty IN ('confirmed','likely')
		WHERE a.start_at BETWEEN ? AND ?`, from, to)
	// Clips with nothing detected form no episode.
	return slices.DeleteFunc(clips, func(k clip) bool { return len(k.categories) == 0 }), err
}

type group struct {
	assets []string
	start  int64
	end    int64
	conf   float64
}

func (c *Core) cluster(clips []clip, topo map[[2]string]edge, breaks map[string]bool, joins map[string]string) []group {
	type open struct {
		group
		last  clip
		named map[string]bool
	}
	var groups []*open
	byAsset := map[string]*open{}
	for _, k := range clips {
		var target *open
		conf := 0.0
		if g := byAsset[joins[k.id]]; g != nil {
			target, conf = g, 1
		} else if !breaks[k.id] {
			for _, g := range slices.Backward(groups) {
				if ok, score := c.joins(g.last, k, g.named, topo); ok && score > conf {
					target, conf = g, score
				}
			}
		}
		if target == nil {
			target = &open{group: group{start: k.start, conf: 1}, named: map[string]bool{}}
			groups = append(groups, target)
		} else {
			target.conf = min(target.conf, conf)
		}
		target.assets = append(target.assets, k.id)
		target.end = max(target.end, k.end)
		target.last = k
		for e := range k.named {
			target.named[e] = true
		}
		byAsset[k.id] = target
	}
	out := make([]group, len(groups))
	for i, g := range groups {
		sort.Strings(g.assets)
		out[i] = g.group
	}
	return out
}

// rebuildEpisodes recomputes the episodes overlapping [from,to], widened to
// whole existing episodes, and writes new revisions only where content changed.
func (c *Core) rebuildEpisodes(ctx context.Context, t *sql.Tx, from, to int64) error {
	pad := int64(time.Hour / time.Millisecond)
	for range 24 {
		var lo, hi sql.NullInt64
		if err := t.QueryRowContext(ctx, "SELECT min(start_at),max(end_at) FROM episode_revisions WHERE status='current' AND end_at>=? AND start_at<=?",
			from-pad, to+pad).Scan(&lo, &hi); err != nil {
			return err
		}
		if (!lo.Valid || lo.Int64 >= from) && (!hi.Valid || hi.Int64 <= to) {
			break
		}
		if lo.Valid {
			from = min(from, lo.Int64)
		}
		if hi.Valid {
			to = max(to, hi.Int64)
		}
	}
	clips, err := c.loadClips(ctx, t, from-pad, to+pad)
	if err != nil {
		return err
	}
	topo := map[[2]string]edge{}
	if err := each(ctx, t, func(r *sql.Rows) error {
		var a, b string
		var lo, hi int64
		err := r.Scan(&a, &b, &lo, &hi)
		topo[[2]string{a, b}] = edge{lo * 1000, hi * 1000}
		return err
	}, "SELECT from_camera,to_camera,min_seconds,max_seconds FROM topology_edges"); err != nil {
		return err
	}
	breaks, joins := map[string]bool{}, map[string]string{}
	if err := each(ctx, t, func(r *sql.Rows) error {
		var kind, a string
		var b sql.NullString
		err := r.Scan(&kind, &a, &b)
		if kind == "break_before" {
			breaks[a] = true
			delete(joins, a)
		} else if b.Valid {
			joins[b.String] = a
			delete(breaks, b.String)
		}
		return err
	}, "SELECT kind,asset_a,asset_b FROM episode_constraints ORDER BY id"); err != nil {
		return err
	}

	type existing struct {
		rev, episode string
		n            int
		conf         float64
		assets       []string
	}
	var old []*existing
	byRev := map[string]*existing{}
	if err := each(ctx, t, func(r *sql.Rows) error {
		var rev, ep, asset string
		var n int
		var conf float64
		if err := r.Scan(&rev, &ep, &n, &conf, &asset); err != nil {
			return err
		}
		e := byRev[rev]
		if e == nil {
			e = &existing{rev: rev, episode: ep, n: n, conf: conf}
			byRev[rev] = e
			old = append(old, e)
		}
		e.assets = append(e.assets, asset)
		return nil
	}, `SELECT v.id,v.episode_id,v.revision,v.confidence,m.asset_id FROM episode_revisions v JOIN episode_assets m ON m.revision_id=v.id
		WHERE v.status='current' AND v.end_at>=? AND v.start_at<=? ORDER BY v.start_at,m.asset_id`, from-pad, to+pad); err != nil {
		return err
	}
	used := map[string]bool{}
	for _, g := range c.cluster(clips, topo, breaks, joins) {
		// The stable logical id follows the largest overlap of assets.
		var match *existing
		best := 0
		for _, e := range old {
			n := 0
			for _, a := range e.assets {
				if slices.Contains(g.assets, a) {
					n++
				}
			}
			if !used[e.episode] && n > best {
				match, best = e, n
			}
		}
		episode, revision := NewID(), 1
		if match != nil {
			used[match.episode] = true
			if slices.Equal(match.assets, g.assets) && match.conf-g.conf < 0.001 && g.conf-match.conf < 0.001 {
				continue
			}
			episode, revision = match.episode, match.n+1
			if err := exec(ctx, t, "UPDATE episode_revisions SET status='superseded' WHERE id=?", match.rev); err != nil {
				return err
			}
		} else if err := exec(ctx, t, "INSERT INTO episodes(id,created_at) VALUES(?,?)", episode, c.now()); err != nil {
			return err
		}
		id := NewID()
		if err := exec(ctx, t, "INSERT INTO episode_revisions(id,episode_id,revision,start_at,end_at,confidence,method,created_at) VALUES(?,?,?,?,?,?,?,?)",
			id, episode, revision, g.start, g.end, g.conf, episodeMethod, c.now()); err != nil {
			return err
		}
		for _, a := range g.assets {
			if err := exec(ctx, t, "INSERT INTO episode_assets(revision_id,asset_id) VALUES(?,?)", id, a); err != nil {
				return err
			}
		}
		if err := c.emit(ctx, t, "episode.updated", episode, ""); err != nil {
			return err
		}
	}
	for _, e := range old {
		if !used[e.episode] {
			if err := exec(ctx, t, "UPDATE episode_revisions SET status='invalidated' WHERE id=?", e.rev); err != nil {
				return err
			}
			if err := c.emit(ctx, t, "episode.updated", e.episode, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// SplitEpisode starts a new episode at the given clip.
func (c *Core) SplitEpisode(ctx context.Context, userID, episodeID, assetID string) error {
	var at int64
	err := c.tx(ctx, func(t *sql.Tx) error {
		var n int
		err := t.QueryRowContext(ctx, `SELECT a.start_at,(SELECT count(*) FROM episode_assets x JOIN media_assets b ON b.id=x.asset_id WHERE x.revision_id=v.id AND b.start_at<a.start_at)
			FROM episode_revisions v JOIN episode_assets m ON m.revision_id=v.id JOIN media_assets a ON a.id=m.asset_id
			WHERE v.episode_id=? AND v.status='current' AND a.id=?`, episodeID, assetID).Scan(&at, &n)
		if err != nil {
			return ErrNotFound
		}
		if n == 0 {
			return invalid("cannot split before the first clip")
		}
		cid := NewID()
		if err := exec(ctx, t, "INSERT INTO corrections(id,author_id,type,target_type,target_id,payload,created_at) VALUES(?,?,'episode_split','episode',?,?,?)",
			cid, userID, episodeID, js(map[string]string{"asset_id": assetID}), c.now()); err != nil {
			return err
		}
		if err := exec(ctx, t, "INSERT INTO episode_constraints(kind,asset_a,correction_id) VALUES('break_before',?,?)", assetID, cid); err != nil {
			return err
		}
		return c.rebuildEpisodes(ctx, t, at, at)
	})
	return err
}

// MergeEpisodes joins the given episodes into the earliest one.
func (c *Core) MergeEpisodes(ctx context.Context, userID string, ids []string) error {
	if len(ids) < 2 || len(ids) > 20 {
		return invalid("merge needs 2 to 20 episodes")
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		type head struct {
			asset string
			at    int64
		}
		var heads []head
		var all []string
		lo, hi := int64(1<<62), int64(0)
		for _, id := range ids {
			var h head
			n := 0
			err := each(ctx, t, func(r *sql.Rows) error {
				var a string
				var s int64
				if err := r.Scan(&a, &s); err != nil {
					return err
				}
				if n == 0 {
					h = head{a, s}
				}
				n++
				all = append(all, a)
				lo, hi = min(lo, s), max(hi, s)
				return nil
			}, `SELECT a.id,a.start_at FROM episode_revisions v JOIN episode_assets m ON m.revision_id=v.id JOIN media_assets a ON a.id=m.asset_id
				WHERE v.episode_id=? AND v.status='current' ORDER BY a.start_at`, id)
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrNotFound
			}
			heads = append(heads, h)
		}
		sort.Slice(heads, func(i, j int) bool { return heads[i].at < heads[j].at })
		cid := NewID()
		if err := exec(ctx, t, "INSERT INTO corrections(id,author_id,type,target_type,target_id,payload,created_at) VALUES(?,?,'episode_merge','episode',?,?,?)",
			cid, userID, ids[0], js(map[string]any{"episodes": ids}), c.now()); err != nil {
			return err
		}
		for _, a := range all {
			if a == heads[0].asset {
				continue
			}
			if err := exec(ctx, t, "INSERT INTO episode_constraints(kind,asset_a,asset_b,correction_id) VALUES('join',?,?,?)", heads[0].asset, a, cid); err != nil {
				return err
			}
		}
		return c.rebuildEpisodes(ctx, t, lo, hi)
	})
}
