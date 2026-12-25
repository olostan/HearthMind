package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
)

// Grouping of unnamed sightings that look alike, so that one tap can name many.
// It is computed when asked for and never stored: a group is not an identity.

const (
	groupFace = 0.45 // SFace cosine; holds across days
	// Set from labelled clips: CLIP finds most pictures of one room alike, and
	// below these, groups mix people.
	groupBody = 0.92 // clothing and shape; only meaningful while clothes are the same
	groupPet  = 0.95
	bodyHours = 6

	continueGap = 5_000   // ms: lost and found again in the same place
	visitGap    = 600_000 // ms: still the same visit
)

type glimpse struct {
	track, asset, category string
	camera, who            string // who is the suggested identity, if any
	at, start, end         int64  // clip start, and the track within it
	boxes                  []box
	face, body, pet        []float32
}

type box struct {
	T int64   `json:"t_ms"`
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// covered is the shared area as a fraction of the smaller box.
func covered(a, b box) float64 {
	w := max(0, min(a.X+a.W, b.X+b.W)-max(a.X, b.X))
	h := max(0, min(a.Y+a.H, b.Y+b.H)-max(a.Y, b.Y))
	if s := min(a.W*a.H, b.W*b.H); s > 0 {
		return w * h / s
	}
	return 0
}

// beside reports two different subjects: on screen together, in different
// places. A tracker sometimes follows one body twice; those boxes coincide.
func beside(a, b glimpse) bool {
	if a.asset != b.asset || min(a.end, b.end)-max(a.start, b.start) <= 1000 {
		return false
	}
	near, same := 0, 0
	for _, p := range a.boxes {
		for _, q := range b.boxes {
			if max(p.T-q.T, q.T-p.T) <= 300 {
				near++
				if covered(p, q) >= 0.5 {
					same++
				}
			}
		}
	}
	return near == 0 || 2*same <= near
}

// continues reports that one sighting carries on where the other left off.
func continues(a, b glimpse) bool {
	if a.asset != b.asset || len(a.boxes) == 0 || len(b.boxes) == 0 {
		return false
	}
	if a.start > b.start {
		a, b = b, a
	}
	if min(a.end, b.end)-max(a.start, b.start) > 1000 {
		return !beside(a, b)
	}
	return b.start-a.end <= continueGap && covered(a.boxes[len(a.boxes)-1], b.boxes[0]) >= 0.5
}

// visits returns a visit number per sighting: one subject coming and going in
// front of one camera, to be named once. Like groups it is only a proposal.
func visits(all []glimpse, like []int) []int {
	of := make([]int, len(all))
	members := make([][]int, len(all))
	for i := range all {
		of[i], members[i] = i, []int{i}
	}
	join := func(i, j int) {
		a, b := of[i], of[j]
		if a == b {
			return
		}
		for _, x := range members[a] {
			for _, y := range members[b] {
				p, q := all[x], all[y]
				if (p.category == "person") != (q.category == "person") || p.who != "" && q.who != "" && p.who != q.who || beside(p, q) {
					return
				}
			}
		}
		for _, y := range members[b] {
			of[y] = a
		}
		members[a], members[b] = append(members[a], members[b]...), nil
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			if continues(all[i], all[j]) {
				join(i, j)
			}
		}
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			a, b := all[i], all[j]
			apart := max(a.at+a.start, b.at+b.start) - min(a.at+a.end, b.at+b.end)
			if a.camera == b.camera && apart <= visitGap && (a.who != "" && a.who == b.who || a.who == "" && b.who == "" && like[i] == like[j]) {
				join(i, j)
			}
		}
	}
	return of
}

// affinity is how far above the grouping bar two sightings are, and whether
// they can be compared at all. Two sightings at the same moment of one clip are
// two different subjects.
func affinity(a, b glimpse) (margin float64, comparable, apart bool) {
	if (a.category == "person") != (b.category == "person") ||
		beside(a, b) {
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
	// Each pair is compared once; merging looks the answer up many times.
	type relation struct {
		margin            float32
		comparable, apart bool
	}
	known := make([]relation, len(all)*len(all))
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			m, ok, apart := affinity(all[i], all[j])
			known[i*len(all)+j] = relation{float32(m), ok, apart}
			known[j*len(all)+i] = known[i*len(all)+j]
			if ok && m > 0 {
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
				r := known[i*len(all)+j]
				clash = clash || r.apart
				if r.comparable {
					sum, n = sum+float64(r.margin), n+1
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

// group sets Visit on every item, and Group on those that look like another.
func (c *Core) group(ctx context.Context, items []ReviewItem) error {
	all := make([]glimpse, len(items))
	for i, v := range items {
		g := &all[i]
		g.track = v.TrackID
		if len(v.Candidates) > 0 && v.Candidates[0].EntityID != nil {
			g.who = *v.Candidates[0].EntityID
		}
		var boxes string
		if err := c.DB.Read.QueryRowContext(ctx, `SELECT t.asset_id,COALESCE(t.corrected_category,t.category),COALESCE(a.start_at,0),t.start_ms,t.end_ms,a.camera_id,t.boxes
			FROM tracks t JOIN media_assets a ON a.id=t.asset_id WHERE t.id=?`, v.TrackID).
			Scan(&g.asset, &g.category, &g.at, &g.start, &g.end, &g.camera, &boxes); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(boxes), &g.boxes); err != nil {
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
	for i, k := range visits(all, of) {
		items[i].Visit = all[k].track
	}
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
