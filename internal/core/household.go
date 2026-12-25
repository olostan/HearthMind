package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Sample is one confirmed example of what somebody looks like.
type Sample struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	AssetID    string `json:"asset_id"`
	StartMS    int64  `json:"start_ms"`
	EndMS      int64  `json:"end_ms"`
	CameraName string `json:"camera_name"`
	Time       string `json:"time"`
}

func (c *Core) activeEntity(ctx context.Context, x q, id string) (kind string, err error) {
	err = x.QueryRowContext(ctx, "SELECT kind FROM entities WHERE id=? AND status='active'", id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return kind, err
}

func (c *Core) samples(ctx context.Context, entityID string) ([]Sample, error) {
	out := []Sample{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s Sample
		var at sql.NullInt64
		if err := r.Scan(&s.ID, &s.Kind, &s.AssetID, &s.StartMS, &s.EndMS, &s.CameraName, &at); err != nil {
			return err
		}
		if at.Valid {
			s.Time = c.At(at.Int64 + s.StartMS)
		}
		out = append(out, s)
		return nil
	}, `SELECT s.id,s.kind,a.id,t.start_ms,t.end_ms,c.name,a.start_at FROM identity_samples s JOIN tracks t ON t.id=s.track_id
		JOIN media_assets a ON a.id=t.asset_id JOIN cameras c ON c.id=a.camera_id
		WHERE s.entity_id=? ORDER BY s.created_at DESC LIMIT 200`, entityID)
	return out, err
}

// rematch re-evaluates recent suggestions after what they were based on changed.
func (c *Core) rematch(ctx context.Context, t q) error {
	var ids []string
	if err := each(ctx, t, func(r *sql.Rows) error {
		var s string
		err := r.Scan(&s)
		ids = append(ids, s)
		return err
	}, "SELECT DISTINCT track_id FROM track_embeddings WHERE created_at>=? LIMIT 1000", c.now()-30*86_400_000); err != nil {
		return err
	}
	for _, id := range ids {
		if err := c.match(ctx, t, id); err != nil {
			return err
		}
	}
	return nil
}

// RemoveSample withdraws one confirmed example. What a person said about that
// clip stays; it just no longer teaches recognition.
func (c *Core) RemoveSample(ctx context.Context, actor, entityID, sampleID string) error {
	err := c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "DELETE FROM identity_samples WHERE id=? AND entity_id=?", sampleID, entityID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if err := c.rematch(ctx, t); err != nil {
			return err
		}
		if err := c.emit(ctx, t, "asset.updated", entityID, ""); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "identity.sample.remove", map[string]any{"entity": entityID})
	})
	if err != nil {
		return err
	}
	return c.RebuildAll(ctx)
}

// Restrictions are what a subject asked HearthMind not to do about them.
type Restrictions struct {
	NoIdentify bool `json:"no_identify"`
	NoRoutines bool `json:"no_routines"`
}

// Restrict applies restrictions about one subject. Turning automatic
// recognition off destroys what it learned; it does not come back.
func (c *Core) Restrict(ctx context.Context, actor, entityID string, in Restrictions) error {
	if in.NoIdentify {
		if err := c.appendLedger("no_identify", entityID); err != nil {
			return err
		}
	}
	err := c.tx(ctx, func(t *sql.Tx) error {
		if _, err := c.activeEntity(ctx, t, entityID); err != nil {
			return err
		}
		if err := exec(ctx, t, "UPDATE entities SET no_identify=?, no_routines=? WHERE id=?", in.NoIdentify, in.NoRoutines, entityID); err != nil {
			return err
		}
		if in.NoIdentify {
			for _, stmt := range []string{
				"DELETE FROM identity_samples WHERE entity_id=?",
				"UPDATE identity_hypotheses SET status='superseded' WHERE entity_id=? AND status='current' AND method<>'correction'",
			} {
				if err := exec(ctx, t, stmt, entityID); err != nil {
					return err
				}
			}
			if err := c.rematch(ctx, t); err != nil {
				return err
			}
		}
		if in.NoRoutines {
			for _, stmt := range []string{"DELETE FROM patterns WHERE subject=?", "DELETE FROM insights WHERE subject=?"} {
				if err := exec(ctx, t, stmt, entityID); err != nil {
					return err
				}
			}
		}
		if err := purgeChat(ctx, t); err != nil {
			return err
		}
		if err := c.emit(ctx, t, "asset.updated", entityID, ""); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "entity.restrict", map[string]any{"entity": entityID, "no_identify": in.NoIdentify, "no_routines": in.NoRoutines})
	})
	if err != nil {
		return err
	}
	if err := c.RebuildAll(ctx); err != nil {
		return err
	}
	return c.truncateWAL(ctx)
}

// Promote turns a recurring visitor into a named household member. It is always
// an explicit act; visitors never become members by being seen often.
func (c *Core) Promote(ctx context.Context, actor, entityID, name string) error {
	name = strings.TrimSpace(name)
	if len(name) > 80 {
		return invalid("name is too long")
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		kind, err := c.activeEntity(ctx, t, entityID)
		if err != nil {
			return err
		}
		if kind != "visitor" {
			return invalid("only a visitor can be promoted")
		}
		if err := exec(ctx, t, "UPDATE entities SET kind='person', name=CASE ?1 WHEN '' THEN name ELSE ?1 END WHERE id=?2", name, entityID); err != nil {
			return err
		}
		if err := c.emit(ctx, t, "asset.updated", entityID, ""); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "entity.promote", map[string]any{"entity": entityID})
	})
}

// StatedLocation is what a person said about where somebody was.
type StatedLocation struct {
	Location string `json:"location"`
	Time     string `json:"time"`
	Author   string `json:"author"`
}

// StateLocation records where a person says somebody is. It is kept as their
// statement and yields to any later recorded sighting.
func (c *Core) StateLocation(ctx context.Context, userID, entityID, location string, at *time.Time) error {
	location = strings.TrimSpace(location)
	if location == "" || len(location) > 80 {
		return invalid("a location is required")
	}
	when := c.now()
	if at != nil {
		when = at.UnixMilli()
	}
	if when > c.now()+60_000 {
		return invalid("the time is in the future")
	}
	err := c.tx(ctx, func(t *sql.Tx) error {
		if _, err := c.activeEntity(ctx, t, entityID); err != nil {
			return err
		}
		return exec(ctx, t, "INSERT INTO corrections(id,author_id,type,target_type,target_id,payload,created_at) VALUES(?,?,'location','entity',?,?,?)",
			NewID(), userID, entityID, js(map[string]any{"entity_id": entityID, "location": location, "at": when}), c.now())
	})
	if err != nil {
		return err
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		if err := c.rebuildLastSeen(ctx, t); err != nil {
			return err
		}
		return c.emit(ctx, t, "asset.updated", entityID, "")
	})
}

func (c *Core) statedLocations(ctx context.Context, entityID string) ([]StatedLocation, error) {
	out := []StatedLocation{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s StatedLocation
		var at int64
		if err := r.Scan(&s.Location, &at, &s.Author); err != nil {
			return err
		}
		s.Time = c.At(at)
		out = append(out, s)
		return nil
	}, `SELECT json_extract(c.payload,'$.location'),json_extract(c.payload,'$.at'),u.name FROM corrections c JOIN users u ON u.id=c.author_id
		WHERE c.type='location' AND c.target_id=? AND json_extract(c.payload,'$.location') IS NOT NULL ORDER BY 2 DESC LIMIT 50`, entityID)
	return out, err
}

// Transparency states, in one place, what is being done with household data.
type Transparency struct {
	Cameras []struct {
		Camera
		Processing []string `json:"processing"`
	} `json:"cameras"`
	Subjects []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Samples int    `json:"samples"`
		Restrictions
	} `json:"subjects"`
	Retention struct {
		VisitorHours int `json:"visitor_retention_hours"`
	} `json:"retention"`
	Outbound struct {
		Push  bool        `json:"push"`
		Cloud CloudStatus `json:"cloud"`
	} `json:"outbound"`
	Backup struct {
		Configured      bool `json:"configured"`
		IncludeEvidence bool `json:"include_evidence"`
	} `json:"backup"`
	LocalModelServer bool `json:"local_model_server"`
}

// slices0 makes an empty list encode as [] rather than null.
func slices0[S ~[]E, E any](s S) S {
	if s == nil {
		return S{}
	}
	return s
}

// Transparency reports the effective configuration, not the intended one.
func (c *Core) Transparency(ctx context.Context) (t Transparency, err error) {
	cams, err := c.Cameras(ctx)
	if err != nil {
		return t, err
	}
	pause, err := c.Pause(ctx)
	if err != nil {
		return t, err
	}
	t.Cameras, t.Subjects = slices0(t.Cameras), slices0(t.Subjects)
	for _, cam := range cams {
		steps := []string{}
		for _, p := range []string{"probe", "perceive", "transcribe", "identify", "describe"} {
			if cam.Policy.Allows(p, pause) && !(p == "probe" && pause == "ingest") {
				steps = append(steps, p)
			}
		}
		t.Cameras = append(t.Cameras, struct {
			Camera
			Processing []string `json:"processing"`
		}{cam, steps})
	}
	err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
		t.Subjects = append(t.Subjects, struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Kind    string `json:"kind"`
			Samples int    `json:"samples"`
			Restrictions
		}{})
		s := &t.Subjects[len(t.Subjects)-1]
		return r.Scan(&s.ID, &s.Name, &s.Kind, &s.Samples, &s.NoIdentify, &s.NoRoutines)
	}, `SELECT e.id,e.name,e.kind,(SELECT count(*) FROM identity_samples s WHERE s.entity_id=e.id),e.no_identify,e.no_routines
		FROM entities e WHERE e.status='active' ORDER BY e.name`)
	if err != nil {
		return t, err
	}
	t.Retention.VisitorHours = c.Cfg.VisitorHours
	t.Outbound.Push = c.Push != nil
	if t.Outbound.Cloud, err = c.CloudStatus(ctx); err != nil {
		return t, err
	}
	backup, err := c.BackupConfig(ctx)
	if err != nil {
		return t, err
	}
	t.Backup.Configured = backup.Dir != "" && len(backup.Recipients) > 0
	t.Backup.IncludeEvidence = backup.IncludeEvidence
	t.LocalModelServer = c.Cfg.ModelServer.Trusted && c.Cfg.ModelServer.URL != ""
	return t, nil
}
