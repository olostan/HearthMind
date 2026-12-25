package core

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// Segment is an attention window chosen by perception.
type Segment struct {
	StartMS int64   `json:"start_ms"`
	EndMS   int64   `json:"end_ms"`
	Reason  string  `json:"reason"`
	Score   float64 `json:"score"`
}

// Interaction is a geometric relation between two tracks: a hypothesis, never
// an action.
type Interaction struct {
	Kind       string  `json:"kind"`
	Subject    string  `json:"subject"`
	Object     string  `json:"object"`
	StartMS    int64   `json:"start_ms"`
	EndMS      int64   `json:"end_ms"`
	Confidence float64 `json:"confidence"`
}

// Sound is a non-speech audio event.
type Sound struct {
	StartMS    int64   `json:"start_ms"`
	EndMS      int64   `json:"end_ms"`
	Label      string  `json:"label"`
	Confidence float64 `json:"confidence"`
}

var segmentReasons = []string{"track_change", "interaction", "ambiguity", "motion"}

var interactionKinds = []string{"carrying", "near"}

// soundWords are the closed label set with its bilingual names and the stems
// that select it in a question.
var soundWords = map[string]struct {
	en, uk string
	stems  []string
}{
	"dog_bark":    {"dog barking", "гавкіт собаки", []string{"bark", "гавк"}},
	"cat_meow":    {"cat meowing", "нявкання кота", []string{"meow", "нявк"}},
	"doorbell":    {"doorbell", "дверний дзвінок", []string{"doorbell", "door bell", "дзвінок", "дзвонил"}},
	"knock":       {"knocking", "стукіт", []string{"knock", "стук", "стукав", "стукал"}},
	"glass_break": {"breaking glass", "звук розбитого скла", []string{"glass", "скло", "скла"}},
	"alarm":       {"alarm", "сигнал тривоги", []string{"alarm", "siren", "тривог", "сирен"}},
	"baby_cry":    {"crying baby", "плач дитини", []string{"crying", "cried", "плач", "плакал"}},
	"vehicle":     {"vehicle sound", "звук транспорту", []string{"engine", "двигун", "мотор"}},
	"door":        {"door sound", "звук дверей", []string{"door slam", "грюкн"}},
	"footsteps":   {"footsteps", "кроки", []string{"footstep", "кроки", "крок"}},
	"water":       {"running water", "звук води", []string{"water running", "running water", "вода тече", "шум води"}},
}

func soundIn(q string) string {
	for _, label := range []string{"doorbell", "dog_bark", "cat_meow", "knock", "glass_break", "alarm", "baby_cry", "footsteps", "water", "door", "vehicle"} {
		if hasStem(q, soundWords[label].stems...) {
			return label
		}
	}
	return ""
}

func validSpan(start, end int64) bool { return start >= 0 && end >= start }

func checkPerception(r *PerceiveResult, keys map[string]bool) error {
	if len(r.Segments) > 32 || len(r.Interactions) > 128 {
		return invalid("too many segments or interactions")
	}
	for _, s := range r.Segments {
		if !validSpan(s.StartMS, s.EndMS) || !slices.Contains(segmentReasons, s.Reason) || s.Score < 0 || s.Score > 1 {
			return invalid("invalid segment")
		}
	}
	for _, i := range r.Interactions {
		if !validSpan(i.StartMS, i.EndMS) || !slices.Contains(interactionKinds, i.Kind) || !keys[i.Subject] || !keys[i.Object] ||
			i.Subject == i.Object || i.Confidence < 0 || i.Confidence > 1 {
			return invalid("invalid interaction")
		}
	}
	return nil
}

func (c *Core) applyAttention(ctx context.Context, t q, l leased, runID string, r *PerceiveResult, ids map[string]string) error {
	add := func(track, object any, typ string, start, end int64, conf float64) error {
		return exec(ctx, t, "INSERT INTO observations(id,run_id,asset_id,track_id,object_track_id,type,start_ms,end_ms,confidence) VALUES(?,?,?,?,?,?,?,?,?)",
			NewID(), runID, l.assetID, track, object, typ, start, end, conf)
	}
	for _, s := range r.Segments {
		if err := add(nil, nil, "attention:"+s.Reason, s.StartMS, s.EndMS, s.Score); err != nil {
			return err
		}
	}
	for _, i := range r.Interactions {
		if err := add(ids[i.Subject], ids[i.Object], "interaction:"+i.Kind, i.StartMS, i.EndMS, i.Confidence); err != nil {
			return err
		}
	}
	return nil
}

func (c *Core) applySounds(ctx context.Context, t q, l leased, runID string, sounds []Sound) error {
	var words []string
	for _, s := range sounds {
		if err := exec(ctx, t, "INSERT INTO observations(id,run_id,asset_id,type,start_ms,end_ms,confidence) VALUES(?,?,?,?,?,?,?)",
			NewID(), runID, l.assetID, "sound:"+s.Label, s.StartMS, s.EndMS, s.Confidence); err != nil {
			return err
		}
		w := soundWords[s.Label].en + " " + soundWords[s.Label].uk
		if !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return nil
	}
	return c.indexText(ctx, t, l.assetID, runID, "label", "", strings.Join(words, " "))
}

// TrackRelation is an interaction between stored tracks.
type TrackRelation struct {
	Kind         string  `json:"kind"`
	SubjectTrack string  `json:"subject_track_id"`
	ObjectTrack  string  `json:"object_track_id"`
	StartMS      int64   `json:"start_ms"`
	EndMS        int64   `json:"end_ms"`
	Confidence   float64 `json:"confidence"`
}

func (c *Core) interactions(ctx context.Context, x q, asset string) ([]TrackRelation, error) {
	out := []TrackRelation{}
	err := each(ctx, x, func(r *sql.Rows) error {
		var v TrackRelation
		err := r.Scan(&v.Kind, &v.SubjectTrack, &v.ObjectTrack, &v.StartMS, &v.EndMS, &v.Confidence)
		out = append(out, v)
		return err
	}, `SELECT substr(o.type,13),o.track_id,o.object_track_id,o.start_ms,o.end_ms,o.confidence FROM observations o
		JOIN processor_runs r ON r.id=o.run_id AND r.status='current'
		WHERE o.asset_id=? AND o.type LIKE 'interaction:%' ORDER BY o.start_ms`, asset)
	return out, err
}

func (c *Core) sounds(ctx context.Context, x q, asset string) ([]Sound, error) {
	out := []Sound{}
	err := each(ctx, x, func(r *sql.Rows) error {
		var v Sound
		err := r.Scan(&v.Label, &v.StartMS, &v.EndMS, &v.Confidence)
		out = append(out, v)
		return err
	}, `SELECT substr(o.type,7),o.start_ms,o.end_ms,o.confidence FROM observations o
		JOIN processor_runs r ON r.id=o.run_id AND r.status='current'
		WHERE o.asset_id=? AND o.type LIKE 'sound:%' ORDER BY o.start_ms`, asset)
	return out, err
}
