package core

// One day across every camera, for the timeline: what was recorded, who was in
// it and when, and where nothing is known.

import (
	"context"
	"database/sql"
	"time"
)

type DayCamera struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type DayPresence struct {
	EntityID  *string `json:"entity_id"`
	Name      *string `json:"name"`
	Category  string  `json:"category"`
	Certainty string  `json:"certainty"`
	StartMS   int64   `json:"start_ms"` // within the clip
	EndMS     int64   `json:"end_ms"`
}

type DayClip struct {
	AssetID    string        `json:"asset_id"`
	CameraID   string        `json:"camera_id"`
	At         int64         `json:"at"` // epoch milliseconds
	DurationMS int64         `json:"duration_ms"`
	Thumbnail  *string       `json:"thumbnail_url"`
	Who        []DayPresence `json:"who"`
}

type DayCoverage struct {
	CameraID string `json:"camera_id"`
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Kind     string `json:"kind"`
}

type DayView struct {
	Date     string        `json:"date"`
	From     int64         `json:"from"`
	To       int64         `json:"to"`
	Cameras  []DayCamera   `json:"cameras"`
	Clips    []DayClip     `json:"clips"`
	Coverage []DayCoverage `json:"coverage"`
}

// Day returns one home-time day; with no date, the latest day with a recording.
func (c *Core) Day(ctx context.Context, date string) (DayView, error) {
	out := DayView{Cameras: []DayCamera{}, Clips: []DayClip{}, Coverage: []DayCoverage{}}
	if date == "" {
		var last sql.NullInt64
		if err := c.DB.Read.QueryRowContext(ctx, "SELECT max(start_at) FROM media_assets WHERE state<>'erased'").Scan(&last); err != nil {
			return out, err
		}
		at := c.now()
		if last.Valid {
			at = last.Int64
		}
		date = time.UnixMilli(at).In(c.Loc).Format(time.DateOnly)
	}
	start, err := time.ParseInLocation(time.DateOnly, date, c.Loc)
	if err != nil {
		return out, invalid("date must be YYYY-MM-DD")
	}
	out.Date, out.From, out.To = date, start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli()

	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var v DayCamera
		err := r.Scan(&v.ID, &v.Name)
		out.Cameras = append(out.Cameras, v)
		return err
	}, "SELECT id,name FROM cameras ORDER BY name"); err != nil {
		return out, err
	}

	index := map[string]int{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var v DayClip
		var thumb int
		if err := r.Scan(&v.AssetID, &v.CameraID, &v.At, &v.DurationMS, &thumb); err != nil {
			return err
		}
		v.Who = []DayPresence{}
		if thumb > 0 {
			u := "/api/v1/assets/" + v.AssetID + "/thumbnail"
			v.Thumbnail = &u
		}
		index[v.AssetID] = len(out.Clips)
		out.Clips = append(out.Clips, v)
		return nil
	}, `SELECT a.id,a.camera_id,a.start_at,COALESCE(a.duration_ms,0),
		EXISTS(SELECT 1 FROM derived_files d WHERE d.asset_id=a.id AND d.kind='thumbnail')
		FROM media_assets a WHERE a.state<>'erased' AND a.start_at>=? AND a.start_at<? ORDER BY a.start_at,a.id`, out.From, out.To); err != nil {
		return out, err
	}

	// Who was on screen. A name appears only where it is confirmed or likely,
	// and only for cameras that still allow analysis and identity.
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var asset string
		var v DayPresence
		var id, name, certainty sql.NullString
		if err := r.Scan(&asset, &v.Category, &v.StartMS, &v.EndMS, &id, &name, &certainty); err != nil {
			return err
		}
		if id.Valid {
			v.EntityID, v.Name, v.Certainty = &id.String, &name.String, certainty.String
		}
		if i, ok := index[asset]; ok {
			out.Clips[i].Who = append(out.Clips[i].Who, v)
		}
		return nil
	}, `SELECT a.id,COALESCE(t.corrected_category,t.category),t.start_ms,t.end_ms,e.id,e.name,h.certainty
		FROM media_assets a JOIN cameras c ON c.id=a.camera_id AND c.p_analysis=1
		JOIN tracks t ON t.asset_id=a.id JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
		LEFT JOIN identity_hypotheses h ON h.id=(SELECT o.id FROM identity_hypotheses o WHERE o.track_id=t.id AND o.status='current'
			AND o.certainty IN ('confirmed','likely') AND c.p_identity=1 ORDER BY o.score DESC LIMIT 1)
		LEFT JOIN entities e ON e.id=h.entity_id AND e.status='active'
		WHERE a.state<>'erased' AND a.start_at>=? AND a.start_at<? AND COALESCE(t.corrected_category,t.category) IN ('person','cat','dog')
		ORDER BY t.start_ms`, out.From, out.To); err != nil {
		return out, err
	}

	err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var v DayCoverage
		if err := r.Scan(&v.CameraID, &v.From, &v.To, &v.Kind); err != nil {
			return err
		}
		v.From, v.To = max(v.From, out.From), min(v.To, out.To)
		out.Coverage = append(out.Coverage, v)
		return nil
	}, `SELECT camera_id,from_at,COALESCE(to_at,?3),kind FROM coverage_records
		WHERE from_at<?2 AND COALESCE(to_at,?3)>?1 ORDER BY from_at`, out.From, out.To, c.now())
	return out, err
}
