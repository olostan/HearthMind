package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

var priorities = map[string]int{"probe": 80, "identify": 75, "perceive": 70, "transcribe": 50, "describe": 40}

// enqueue creates a job once per semantic key. It silently does nothing when
// policy denies the processor.
func (c *Core) enqueue(ctx context.Context, t q, processor, assetID string, cam Camera, reprocessGen, priority int) error {
	pause, err := c.setting(ctx, t, "pause", "none")
	if err != nil {
		return err
	}
	p, ok, err := c.processor(ctx, t, processor)
	if err != nil {
		return err
	}
	if !ok || !cam.Policy.Allows(processor, pause) {
		return nil
	}
	cfg := c.Cfg.ProcessorHash(processor) + "." + strconv.FormatInt(cam.PolicyVersion, 10)
	key := fmt.Sprintf("%s@%s:%s:%s:%s:%d", processor, p.Version, assetID, cfg, p.ModelRev, reprocessGen)
	return exec(ctx, t, `INSERT INTO jobs(id,processor,version,model_rev,asset_id,config_hash,reprocess_gen,idem_key,policy_version,priority,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(idem_key) DO UPDATE SET state='PENDING', attempts=0, finished_at=NULL, blocked_reason=NULL
		WHERE jobs.state='CANCELLED'`,
		NewID(), processor, p.Version, p.ModelRev, assetID, cfg, reprocessGen, key, cam.PolicyVersion, priority, c.now())
}

func (c *Core) requeueCamera(ctx context.Context, t *sql.Tx, cam Camera) error {
	type pending struct {
		processor, asset string
		gen, prio        int
	}
	var list []pending
	err := each(ctx, t, func(r *sql.Rows) error {
		var p pending
		err := r.Scan(&p.processor, &p.asset, &p.gen, &p.prio)
		list = append(list, p)
		return err
	}, `SELECT j.processor,j.asset_id,j.reprocess_gen,j.priority FROM jobs j JOIN media_assets a ON a.id=j.asset_id
		WHERE a.camera_id=? AND j.state IN ('PENDING','RUNNING')`, cam.ID)
	if err != nil {
		return err
	}
	err = exec(ctx, t, `UPDATE jobs SET state='CANCELLED', lease_owner=NULL, finished_at=?
		WHERE state IN ('PENDING','RUNNING') AND asset_id IN (SELECT id FROM media_assets WHERE camera_id=?)`, c.now(), cam.ID)
	if err != nil {
		return err
	}
	for _, p := range list {
		if err := c.enqueue(ctx, t, p.processor, p.asset, cam, p.gen, p.prio); err != nil {
			return err
		}
	}
	return nil
}

// Capability is what a worker can run.
type Capability struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	ModelRev string `json:"model_rev"`
}

type Input struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	TMS  int64  `json:"t_ms"`
}

type Job struct {
	ID           string         `json:"id"`
	Generation   int64          `json:"generation"`
	Processor    string         `json:"processor"`
	Version      string         `json:"version"`
	ModelRev     string         `json:"model_rev"`
	AssetID      string         `json:"asset_id"`
	LeaseSeconds int            `json:"lease_seconds"`
	Params       map[string]any `json:"params"`
	Inputs       []Input        `json:"inputs"`
}

// expire returns abandoned leases to the queue, or fails them for good.
func (c *Core) expire(ctx context.Context, t q) error {
	now := c.now()
	return exec(ctx, t, `UPDATE jobs SET
		state=CASE WHEN attempts>=max_attempts THEN 'PERMANENT_FAILURE' ELSE 'PENDING' END,
		lease_owner=NULL, error_class='transient', last_error='lease expired',
		finished_at=CASE WHEN attempts>=max_attempts THEN ? END
		WHERE state='RUNNING' AND lease_expires_at<?`, now, now)
}

// Claim hands the best compatible job to a worker, or returns nil.
func (c *Core) Claim(ctx context.Context, worker string, caps []Capability) (*Job, error) {
	var job *Job
	err := c.tx(ctx, func(t *sql.Tx) error {
		if err := c.expire(ctx, t); err != nil {
			return err
		}
		pause, err := c.setting(ctx, t, "pause", "none")
		if err != nil {
			return err
		}
		held, err := c.HeldUntil(ctx, t)
		if err != nil {
			return err
		}
		gpuHeld, err := c.GPUHeldUntil(ctx, t)
		if err != nil {
			return err
		}
		// A worker offers several processors: the most urgent is served first,
		// so that a clip is recognised before the next one is looked at.
		ordered := slices.Clone(caps)
		slices.SortStableFunc(ordered, func(a, b Capability) int { return priorities[b.Name] - priorities[a.Name] })
		for _, cp := range ordered {
			// Held descriptions stay queued; everything else carries on.
			if cp.Name == "describe" && !held.IsZero() || cp.Name != "probe" && !gpuHeld.IsZero() {
				continue
			}
			if cp.Name == "describe" {
				var waiting int
				if err := t.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE state IN ('PENDING','RUNNING')
					AND processor IN ('perceive','identify','transcribe')`).Scan(&waiting); err != nil {
					return err
				}
				if waiting > describeYields {
					continue
				}
			}
			// Deny before dispatch: the current policy is checked, not the one
			// that existed when the job was created.
			var j Job
			var camID string
			var policy int64
			err := t.QueryRowContext(ctx, `SELECT j.id,j.asset_id,a.camera_id,j.policy_version,j.lease_generation FROM jobs j
				JOIN media_assets a ON a.id=j.asset_id
				WHERE j.state='PENDING' AND j.processor=? AND j.version=? AND j.model_rev=? AND j.not_before<=? AND a.state='available'
				-- A description is told who is in the boxes: recognition goes first.
				AND (j.processor<>'describe' OR NOT EXISTS(SELECT 1 FROM jobs i WHERE i.asset_id=j.asset_id
					AND i.processor='identify' AND i.state IN ('PENDING','RUNNING')))
				ORDER BY j.priority DESC, a.start_at DESC, j.created_at LIMIT 1`, cp.Name, cp.Version, cp.ModelRev, c.now()).
				Scan(&j.ID, &j.AssetID, &camID, &policy, &j.Generation)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			cam, err := camera(ctx, t, camID)
			if err != nil {
				return err
			}
			if !cam.Policy.Allows(cp.Name, pause) || cam.PolicyVersion != policy {
				return exec(ctx, t, "UPDATE jobs SET state='CANCELLED', finished_at=? WHERE id=?", c.now(), j.ID)
			}
			j.Generation++
			j.Processor, j.Version, j.ModelRev = cp.Name, cp.Version, cp.ModelRev
			j.LeaseSeconds = int(c.Cfg.LeaseTTL.Std() / time.Second)
			j.Params = map[string]any{"masks": cam.Masks}
			if cp.Name == "probe" {
				// A derived proxy carries sound only when audio is permitted.
				j.Params["audio"] = cam.Policy.Audio
			}
			for k, v := range c.Cfg.Processors[cp.Name].Params {
				if k != "masks" && k != "tracks" && k != "audio" {
					j.Params[k] = v
				}
			}
			err = exec(ctx, t, `UPDATE jobs SET state='RUNNING', lease_generation=?, lease_owner=?, lease_expires_at=?, attempts=attempts+1, blocked_reason=NULL WHERE id=?`,
				j.Generation, worker, c.now()+c.Cfg.LeaseTTL.Std().Milliseconds(), j.ID)
			if err != nil {
				return err
			}
			if err := c.jobInputs(ctx, t, &j); err != nil {
				return err
			}
			job = &j
			return nil
		}
		return nil
	})
	return job, err
}

func (c *Core) jobInputs(ctx context.Context, t q, j *Job) error {
	j.Inputs = []Input{}
	switch j.Processor {
	case "identify":
		type tr struct {
			ID       string          `json:"track_id"`
			Category string          `json:"category"`
			Boxes    json.RawMessage `json:"boxes"`
		}
		tracks := []tr{}
		err := each(ctx, t, func(r *sql.Rows) error {
			var x tr
			var boxes string
			err := r.Scan(&x.ID, &x.Category, &boxes)
			x.Boxes = json.RawMessage(boxes)
			tracks = append(tracks, x)
			return err
		}, `SELECT t.id,COALESCE(t.corrected_category,t.category),t.boxes FROM tracks t JOIN processor_runs r ON r.id=t.run_id
			WHERE t.asset_id=? AND r.status='current' AND COALESCE(t.corrected_category,t.category) IN ('person','cat','dog')`, j.AssetID)
		if err != nil {
			return err
		}
		j.Params["tracks"] = tracks
	case "describe":
		return each(ctx, t, func(r *sql.Rows) error {
			var in Input
			err := r.Scan(&in.ID, &in.Kind, &in.TMS)
			j.Inputs = append(j.Inputs, in)
			return err
		}, `SELECT d.id,d.kind,COALESCE(d.t_ms,0) FROM derived_files d JOIN processor_runs r ON r.id=d.run_id
			WHERE d.asset_id=? AND d.kind='keyframe' AND r.status='current' ORDER BY d.t_ms`, j.AssetID)
	}
	return nil
}

type leased struct {
	id, processor, version, modelRev, assetID, cameraID, config, state string
	owner                                                              sql.NullString
	generation, policy, expires                                        int64
	attempts, maxAttempts, reprocess                                   int
	result                                                             sql.NullString
}

func jobRow(ctx context.Context, x q, id string) (leased, error) {
	var l leased
	var exp sql.NullInt64
	err := x.QueryRowContext(ctx, `SELECT j.id,j.processor,j.version,j.model_rev,j.asset_id,a.camera_id,j.config_hash,j.state,
		j.lease_owner,j.lease_generation,j.policy_version,j.lease_expires_at,j.attempts,j.max_attempts,j.reprocess_gen,j.result_sha256
		FROM jobs j JOIN media_assets a ON a.id=j.asset_id WHERE j.id=?`, id).
		Scan(&l.id, &l.processor, &l.version, &l.modelRev, &l.assetID, &l.cameraID, &l.config, &l.state,
			&l.owner, &l.generation, &l.policy, &exp, &l.attempts, &l.maxAttempts, &l.reprocess, &l.result)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	l.expires = exp.Int64
	return l, err
}

// live verifies that worker still holds this generation, unexpired, and that
// policy still permits the work.
func (c *Core) live(ctx context.Context, x q, worker, id string, gen int64) (leased, Camera, error) {
	l, err := jobRow(ctx, x, id)
	if err != nil {
		return l, Camera{}, err
	}
	if l.state != "RUNNING" || l.generation != gen || l.owner.String != worker || l.expires < c.now() {
		return l, Camera{}, ErrStale
	}
	cam, err := camera(ctx, x, l.cameraID)
	if err != nil {
		return l, cam, err
	}
	pause, err := c.setting(ctx, x, "pause", "none")
	if err != nil {
		return l, cam, err
	}
	if !cam.Policy.Allows(l.processor, pause) || cam.PolicyVersion != l.policy {
		return l, cam, ErrStale
	}
	return l, cam, nil
}

// Heartbeat extends the database job lease (not any GPU lease).
func (c *Core) Heartbeat(ctx context.Context, worker, id string, gen int64) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		if _, _, err := c.live(ctx, t, worker, id, gen); err != nil {
			return err
		}
		return exec(ctx, t, "UPDATE jobs SET lease_expires_at=? WHERE id=?", c.now()+c.Cfg.LeaseTTL.Std().Milliseconds(), id)
	})
}

// Fail records an execution failure with bounded backoff.
func (c *Core) Fail(ctx context.Context, worker, id string, gen int64, class, message string) error {
	if !slices.Contains([]string{"transient", "resource", "bad_input", "bug"}, class) {
		return invalid("unknown error class")
	}
	if len(message) > 300 {
		message = message[:300]
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		l, _, err := c.live(ctx, t, worker, id, gen)
		if err != nil {
			return err
		}
		state := "PENDING"
		if class == "bad_input" || l.attempts >= l.maxAttempts {
			state = "PERMANENT_FAILURE"
			if err := c.emit(ctx, t, "system.alert", id, l.cameraID); err != nil {
				return err
			}
		}
		backoff := min(time.Duration(1<<min(l.attempts, 10))*5*time.Second, time.Hour)
		return exec(ctx, t, `UPDATE jobs SET state=?, lease_owner=NULL, error_class=?, last_error=?, not_before=?,
			finished_at=CASE WHEN ?='PERMANENT_FAILURE' THEN ? END WHERE id=?`,
			state, class, message, c.now()+backoff.Milliseconds(), state, c.now(), id)
	})
}

// Release returns a job without consuming an attempt: a busy GPU or a missing
// capability is a delay, not a failure.
func (c *Core) Release(ctx context.Context, worker, id string, gen int64, reason string) error {
	if len(reason) > 120 {
		reason = reason[:120]
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		l, err := jobRow(ctx, t, id)
		if err != nil {
			return err
		}
		if l.state != "RUNNING" || l.generation != gen || l.owner.String != worker {
			return ErrStale
		}
		return exec(ctx, t, "UPDATE jobs SET state='PENDING', lease_owner=NULL, attempts=MAX(attempts-1,0), blocked_reason=?, not_before=? WHERE id=?",
			reason, c.now()+30_000, id)
	})
}

// Retry requeues a permanently failed job on operator request.
func (c *Core) Retry(ctx context.Context, actor, id string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "UPDATE jobs SET state='PENDING', attempts=0, not_before=0, finished_at=NULL WHERE id=? AND state='PERMANENT_FAILURE'", id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrConflict
		}
		return c.audit(ctx, t, actor, "job.retry", map[string]any{"job": id})
	})
}

// Reprocess queues a new revision of the given processors for one clip.
func (c *Core) Reprocess(ctx context.Context, actor, assetID string, processors []string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		var camID, state string
		if err := t.QueryRowContext(ctx, "SELECT camera_id,state FROM media_assets WHERE id=?", assetID).Scan(&camID, &state); err != nil {
			return ErrNotFound
		}
		if state != "available" {
			return fmt.Errorf("%w: evidence is not available", ErrConflict)
		}
		cam, err := camera(ctx, t, camID)
		if err != nil {
			return err
		}
		pause, err := c.setting(ctx, t, "pause", "none")
		if err != nil {
			return err
		}
		for _, p := range processors {
			if !cam.Policy.Allows(p, pause) {
				return fmt.Errorf("%w: %s is disabled for this camera", ErrForbidden, p)
			}
			var gen int
			if err := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(reprocess_gen),-1)+1 FROM jobs WHERE asset_id=? AND processor=?", assetID, p).Scan(&gen); err != nil {
				return err
			}
			if err := c.enqueue(ctx, t, p, assetID, cam, gen, 30); err != nil {
				return err
			}
		}
		return c.audit(ctx, t, actor, "asset.reprocess", map[string]any{"asset": assetID, "processors": processors})
	})
}
