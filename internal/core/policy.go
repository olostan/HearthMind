package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// Policy is the set of independent per-camera permissions. All default to off.
type Policy struct {
	Capture   bool `json:"capture"`
	Analysis  bool `json:"analysis"`
	Identity  bool `json:"identity"`
	Audio     bool `json:"audio"`
	Describe  bool `json:"describe"`
	Export    bool `json:"export"`
	CloudText bool `json:"cloud_text"`
}

type Camera struct {
	ID             string        `json:"id"`
	Slug           string        `json:"slug"`
	Name           string        `json:"name"`
	Location       string        `json:"location"`
	Timezone       string        `json:"timezone"`
	SourceProvider string        `json:"source_provider"`
	SourceRef      string        `json:"source_ref"`
	Policy         Policy        `json:"policy"`
	Masks          [][][]float64 `json:"masks"`
	PolicyVersion  int64         `json:"-"`
	RetainDays     int           `json:"retain_days"`
}

// Allows says whether a processor may run for this camera under the pause mode.
// Unknown processors are denied.
func (p Policy) Allows(processor, pause string) bool {
	if processor == "probe" {
		return p.Capture
	}
	if pause == "analysis" || !p.Capture || !p.Analysis {
		return false
	}
	switch processor {
	case "perceive":
		return true
	case "transcribe":
		return p.Audio
	case "identify":
		return p.Identity
	case "describe":
		return p.Describe
	}
	return false
}

const cameraCols = `id,slug,name,location,timezone,source_provider,source_ref,p_capture,p_analysis,p_identity,p_audio,p_describe,p_export,p_cloud_text,masks,policy_version,retain_days`

func scanCamera(s interface{ Scan(...any) error }) (Camera, error) {
	var c Camera
	var masks string
	p := &c.Policy
	err := s.Scan(&c.ID, &c.Slug, &c.Name, &c.Location, &c.Timezone, &c.SourceProvider, &c.SourceRef,
		&p.Capture, &p.Analysis, &p.Identity, &p.Audio, &p.Describe, &p.Export, &p.CloudText, &masks, &c.PolicyVersion, &c.RetainDays)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(masks), &c.Masks)
}

func camera(ctx context.Context, x q, id string) (Camera, error) {
	return scanCamera(x.QueryRowContext(ctx, "SELECT "+cameraCols+" FROM cameras WHERE id=? OR slug=?", id, id))
}

// Cameras lists all cameras.
func (c *Core) Cameras(ctx context.Context) ([]Camera, error) {
	out := []Camera{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		cam, err := scanCamera(r)
		out = append(out, cam)
		return err
	}, "SELECT "+cameraCols+" FROM cameras ORDER BY name")
	return out, err
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,48}$`)

// CreateCamera registers a camera with every permission off.
func (c *Core) CreateCamera(ctx context.Context, actor string, in Camera) (Camera, error) {
	if !slugRe.MatchString(in.Slug) || in.Name == "" {
		return Camera{}, invalid("slug (a-z, 0-9, -) and name are required")
	}
	if in.Timezone == "" {
		in.Timezone = c.Cfg.Timezone
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return Camera{}, invalid("unknown timezone")
	}
	if in.SourceProvider == "" {
		in.SourceProvider = "manual"
	}
	id := NewID()
	err := c.tx(ctx, func(t *sql.Tx) error {
		err := exec(ctx, t, "INSERT INTO cameras(id,slug,name,location,timezone,source_provider,source_ref,created_at) VALUES(?,?,?,?,?,?,?,?)",
			id, in.Slug, in.Name, in.Location, in.Timezone, in.SourceProvider, in.SourceRef, c.now())
		if err != nil {
			return errors.Join(ErrConflict, err)
		}
		if err := exec(ctx, t, "INSERT INTO coverage_records(camera_id,from_at,kind,reason,source,created_at) VALUES(?,?,'disabled','capture not enabled','policy',?)", id, c.now(), c.now()); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "camera.create", map[string]any{"camera": id})
	})
	if err != nil {
		return Camera{}, err
	}
	return camera(ctx, c.DB.Read, id)
}

// CameraPatch changes metadata or policy; nil fields stay as they are.
type CameraPatch struct {
	Name     *string         `json:"name"`
	Location *string         `json:"location"`
	Policy   map[string]bool `json:"policy"`
	Masks    *[][][]float64  `json:"masks"`
	// RetainDays of 0 keeps originals forever.
	RetainDays *int `json:"retain_days"`
}

func validMasks(m [][][]float64) bool {
	if len(m) > 32 {
		return false
	}
	for _, poly := range m {
		if len(poly) < 3 || len(poly) > 64 {
			return false
		}
		for _, pt := range poly {
			if len(pt) != 2 || pt[0] < 0 || pt[0] > 1 || pt[1] < 0 || pt[1] > 1 {
				return false
			}
		}
	}
	return true
}

// UpdateCamera applies a policy change at once: in-flight work is cancelled, and
// a mask change invalidates every derived picture made without it.
func (c *Core) UpdateCamera(ctx context.Context, actor, id string, patch CameraPatch) (Camera, error) {
	var out Camera
	var drop []fileRef
	err := c.tx(ctx, func(t *sql.Tx) error {
		cam, err := camera(ctx, t, id)
		if err != nil {
			return err
		}
		if patch.Name != nil && *patch.Name != "" {
			cam.Name = *patch.Name
		}
		if d := patch.RetainDays; d != nil {
			if *d < 0 || *d > 3650 {
				return invalid("retain_days must be 0 to 3650")
			}
			if err := exec(ctx, t, "UPDATE cameras SET retain_days=? WHERE id=?", *d, cam.ID); err != nil {
				return err
			}
			if err := c.audit(ctx, t, actor, "policy.retention", map[string]any{"camera": cam.ID, "days": *d}); err != nil {
				return err
			}
			cam.RetainDays = *d
		}
		if patch.Location != nil {
			cam.Location = *patch.Location
		}
		p := &cam.Policy
		fields := map[string]*bool{"capture": &p.Capture, "analysis": &p.Analysis, "identity": &p.Identity,
			"audio": &p.Audio, "describe": &p.Describe, "export": &p.Export, "cloud_text": &p.CloudText}
		was := cam.Policy
		for k, v := range patch.Policy {
			f, ok := fields[k]
			if !ok {
				return invalid("unknown permission %q", k)
			}
			*f = v
		}
		masksChanged := false
		if patch.Masks != nil {
			if !validMasks(*patch.Masks) {
				return invalid("masks must be polygons of normalised points")
			}
			masksChanged = js(cam.Masks) != js(*patch.Masks)
			cam.Masks = *patch.Masks
		}
		if cam.Masks == nil {
			cam.Masks = [][][]float64{}
		}
		changed := was != cam.Policy || masksChanged
		if changed {
			cam.PolicyVersion++
		}
		err = exec(ctx, t, `UPDATE cameras SET name=?,location=?,p_capture=?,p_analysis=?,p_identity=?,p_audio=?,p_describe=?,p_export=?,p_cloud_text=?,masks=?,policy_version=? WHERE id=?`,
			cam.Name, cam.Location, p.Capture, p.Analysis, p.Identity, p.Audio, p.Describe, p.Export, p.CloudText, js(cam.Masks), cam.PolicyVersion, cam.ID)
		if err != nil {
			return err
		}
		out = cam
		if !changed {
			return nil
		}
		if was.Capture != p.Capture {
			if err := c.coverageSwitch(ctx, t, cam.ID, "disabled", "capture not enabled", !p.Capture); err != nil {
				return err
			}
		}
		// Unfinished work carries the old policy revision. Cancel it and queue
		// the still-permitted part again under the new one.
		if err := c.requeueCamera(ctx, t, cam); err != nil {
			return err
		}
		if was.Identity && !p.Identity {
			// Withdrawn consent removes biometric and appearance vectors.
			for _, table := range []string{"track_embeddings", "identity_samples"} {
				if err := exec(ctx, t, "DELETE FROM "+table+" WHERE track_id IN (SELECT t.id FROM tracks t JOIN media_assets a ON a.id=t.asset_id WHERE a.camera_id=?)", cam.ID); err != nil {
					return err
				}
			}
		}
		// Masks and withdrawn audio consent both make derived media stale.
		if masksChanged || (was.Audio && !p.Audio) {
			drop, err = c.invalidateCamera(ctx, t, cam)
			if err != nil {
				return err
			}
		}
		if err := purgeChat(ctx, t); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "policy.update", map[string]any{"camera": cam.ID, "version": cam.PolicyVersion, "policy": cam.Policy, "masks": len(cam.Masks)})
	})
	if err != nil {
		return Camera{}, err
	}
	c.removeFiles(drop)
	return out, nil
}

func (c *Core) coverageSwitch(ctx context.Context, t q, cameraID, kind, reason string, open bool) error {
	if !open {
		return exec(ctx, t, "UPDATE coverage_records SET to_at=? WHERE camera_id=? AND kind=? AND to_at IS NULL", c.now(), cameraID, kind)
	}
	return exec(ctx, t, "INSERT INTO coverage_records(camera_id,from_at,kind,reason,source,created_at) VALUES(?,?,?,?,'policy',?)",
		cameraID, c.now(), kind, reason, c.now())
}

// Pause returns "none", "ingest" or "analysis".
func (c *Core) Pause(ctx context.Context) (string, error) {
	return c.setting(ctx, c.DB.Read, "pause", "none")
}

// SetPause pauses HearthMind's own ingestion or analysis. It cannot stop a
// camera vendor from recording. Clips that arrive during an analysis pause are
// not analysed later without an explicit reprocess request.
func (c *Core) SetPause(ctx context.Context, actor, mode string) error {
	if mode != "none" && mode != "ingest" && mode != "analysis" {
		return invalid("pause must be none, ingest or analysis")
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		was, err := c.setting(ctx, t, "pause", "none")
		if err != nil || was == mode {
			return err
		}
		if err := setSetting(ctx, t, "pause", mode); err != nil {
			return err
		}
		cams := []string{}
		if err := each(ctx, t, func(r *sql.Rows) error {
			var id string
			err := r.Scan(&id)
			cams = append(cams, id)
			return err
		}, "SELECT id FROM cameras"); err != nil {
			return err
		}
		for _, id := range cams {
			if was != "none" {
				if err := c.coverageSwitch(ctx, t, id, "paused", was, false); err != nil {
					return err
				}
			}
			if mode != "none" {
				if err := c.coverageSwitch(ctx, t, id, "paused", mode, true); err != nil {
					return err
				}
			}
		}
		if mode == "analysis" {
			if err := exec(ctx, t, "UPDATE jobs SET state='CANCELLED', lease_owner=NULL, finished_at=? WHERE state IN ('PENDING','RUNNING') AND processor<>'probe'", c.now()); err != nil {
				return err
			}
		}
		return c.audit(ctx, t, actor, "privacy.pause", map[string]any{"mode": mode})
	})
}
