package core

import (
	"context"
	"database/sql"
	"sort"
)

// Grouping of unnamed sightings that look alike, so that one tap can name many.
// It is computed when asked for and never stored: a group is not an identity.

const (
	groupFace = 0.45 // SFace cosine; holds across days
	groupBody = 0.70 // clothing and shape; only meaningful while clothes are the same
	groupPet  = 0.75
	bodyHours = 6
)

type glimpse struct {
	track, asset, category string
	at, start, end         int64 // clip start, and the track within it
	face, body, pet        []float32
}

// affinity is how far above the grouping bar two sightings are, and whether
// they can be compared at all. Two sightings at the same moment of one clip are
// two different subjects.
func affinity(a, b glimpse) (margin float64, comparable, apart bool) {
	if (a.category == "person") != (b.category == "person") ||
		a.asset == b.asset && min(a.end, b.end)-max(a.start, b.start) > 1000 {
		return 0, false, true
	}
	switch {
	case a.face != nil && b.face != nil:
		return cosine(a.face, b.face) - groupFace, true, false
	case max(a.at, b.at)-min(a.at, b.at) > bodyHours*3_600_000:
		return 0, false, false
	case a.body != nil && b.body != nil:
		return cosine(a.body, b.body) - groupBody, true, false
	case a.pet != nil && b.pet != nil:
		return cosine(a.pet, b.pet) - groupPet, true, false
	}
	return 0, false, false
}

// cluster returns a group number per sighting. The most alike pairs join first,
// and two groups join only if they are alike on average and nobody in one was
// seen beside somebody in the other.
func cluster(all []glimpse) []int {
	type pair struct {
		i, j   int
		margin float64
	}
	var pairs []pair
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			if m, ok, _ := affinity(all[i], all[j]); ok && m > 0 {
				pairs = append(pairs, pair{i, j, m})
			}
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].margin > pairs[j].margin })
	of := make([]int, len(all))
	members := make([][]int, len(all))
	for i := range all {
		of[i], members[i] = i, []int{i}
	}
	for _, p := range pairs {
		a, b := of[p.i], of[p.j]
		if a == b {
			continue
		}
		sum, n, clash := 0.0, 0, false
		for _, i := range members[a] {
			for _, j := range members[b] {
				m, ok, apart := affinity(all[i], all[j])
				clash = clash || apart
				if ok {
					sum, n = sum+m, n+1
				}
			}
		}
		if clash || sum/float64(n) <= 0 {
			continue
		}
		for _, j := range members[b] {
			of[j] = a
		}
		members[a], members[b] = append(members[a], members[b]...), nil
	}
	return of
}

// group sets Group on the items that look like another item.
func (c *Core) group(ctx context.Context, items []ReviewItem) error {
	all := make([]glimpse, len(items))
	for i, v := range items {
		g := &all[i]
		g.track = v.TrackID
		if err := c.DB.Read.QueryRowContext(ctx, `SELECT t.asset_id,COALESCE(t.corrected_category,t.category),COALESCE(a.start_at,0),t.start_ms,t.end_ms
			FROM tracks t JOIN media_assets a ON a.id=t.asset_id WHERE t.id=?`, v.TrackID).
			Scan(&g.asset, &g.category, &g.at, &g.start, &g.end); err != nil {
			return err
		}
		if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
			var kind string
			var b []byte
			if err := r.Scan(&kind, &b); err != nil {
				return err
			}
			switch kind {
			case "face":
				g.face = decodeVec(b)
			case "body":
				g.body = decodeVec(b)
			case "pet":
				g.pet = decodeVec(b)
			}
			return nil
		}, "SELECT kind,vec FROM track_embeddings WHERE track_id=?", v.TrackID); err != nil {
			return err
		}
	}
	of := cluster(all)
	size := map[int]int{}
	for _, g := range of {
		size[g]++
	}
	for i, g := range of {
		if size[g] > 1 {
			items[i].Group = items[g].TrackID
		}
	}
	// Largest groups first: they are where one tap does the most.
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := of[order[i]], of[order[j]]
		if size[a] != size[b] {
			return size[a] > size[b]
		}
		return a < b
	})
	sorted := make([]ReviewItem, len(items))
	for i, k := range order {
		sorted[i] = items[k]
	}
	copy(items, sorted)
	return nil
}
