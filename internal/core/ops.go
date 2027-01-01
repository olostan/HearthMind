package core

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Revision is what one processing run concluded, kept after it was superseded.
type Revision struct {
	RunID       string         `json:"run_id"`
	Processor   string         `json:"processor"`
	Version     string         `json:"version"`
	ModelRev    string         `json:"model_rev"`
	Status      string         `json:"status"`
	FinishedAt  string         `json:"finished_at"`
	Categories  map[string]int `json:"categories"`
	Transcript  string         `json:"transcript"`
	Description string         `json:"description"`
}

// Revisions lets an old and a new result for one clip be compared. Content a
// camera may no longer produce is not shown.
func (c *Core) Revisions(ctx context.Context, assetID, lang string) ([]Revision, error) {
	var camID, state string
	err := c.DB.Read.QueryRowContext(ctx, "SELECT camera_id,state FROM media_assets WHERE id=?", assetID).Scan(&camID, &state)
	if errors.Is(err, sql.ErrNoRows) || state == "erased" {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	cam, err := camera(ctx, c.DB.Read, camID)
	if err != nil {
		return nil, err
	}
	out := []Revision{}
	err = each(ctx, c.DB.Read, func(r *sql.Rows) error {
		v := Revision{Categories: map[string]int{}}
		var at int64
		if err := r.Scan(&v.RunID, &v.Processor, &v.Version, &v.ModelRev, &v.Status, &at); err != nil {
			return err
		}
		v.FinishedAt = c.At(at)
		out = append(out, v)
		return nil
	}, "SELECT id,processor,version,model_rev,status,finished_at FROM processor_runs WHERE asset_id=? ORDER BY finished_at DESC LIMIT 100", assetID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		v := &out[i]
		if cam.Policy.Analysis {
			if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
				var cat string
				var n int
				err := r.Scan(&cat, &n)
				v.Categories[cat] = n
				return err
			}, "SELECT COALESCE(corrected_category,category),count(*) FROM tracks WHERE run_id=? GROUP BY 1", v.RunID); err != nil {
				return nil, err
			}
		}
		text := func(dst *string, query string, args ...any) error {
			var parts []string
			err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
				var s string
				err := r.Scan(&s)
				parts = append(parts, s)
				return err
			}, query, append([]any{v.RunID}, args...)...)
			*dst = strings.Join(parts, " ")
			return err
		}
		if cam.Policy.Audio {
			if err := text(&v.Transcript, "SELECT text FROM transcripts WHERE run_id=? ORDER BY start_ms LIMIT 200"); err != nil {
				return nil, err
			}
		}
		if cam.Policy.Describe {
			if err := text(&v.Description, "SELECT text FROM clip_descriptions WHERE run_id=? AND language=?", lang); err != nil {
				return nil, err
			}
			if v.Description, err = c.render(ctx, c.DB.Read, lang, v.Description, true); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// BatchReprocess selects a bounded set of recordings to process again.
type BatchReprocess struct {
	Processors      []string   `json:"processors"`
	Camera          string     `json:"camera"`
	From            *time.Time `json:"from"`
	To              *time.Time `json:"to"`
	BelowConfidence float64    `json:"below_confidence"`
	Limit           int        `json:"limit"`
}

var processorNames = []string{"probe", "perceive", "transcribe", "identify", "describe"}

// ReprocessMany queues the selection at low priority, newest first. Clips whose
// camera no longer permits a step are skipped.
func (c *Core) ReprocessMany(ctx context.Context, actor string, in BatchReprocess) (int, error) {
	if len(in.Processors) == 0 {
		return 0, invalid("choose at least one processor")
	}
	for _, p := range in.Processors {
		if !slices.Contains(processorNames, p) {
			return 0, invalid("unknown processor")
		}
	}
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 500
	}
	from, to := int64(0), c.now()+86_400_000
	if in.From != nil {
		from = in.From.UnixMilli()
	}
	if in.To != nil {
		to = in.To.UnixMilli()
	}
	var ids []string
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s string
		err := r.Scan(&s)
		ids = append(ids, s)
		return err
	}, `SELECT a.id FROM media_assets a WHERE a.state='available' AND (?1='' OR a.camera_id=?1)
		AND COALESCE(a.start_at,a.ingested_at) BETWEEN ?2 AND ?3
		AND (?4=0 OR EXISTS(SELECT 1 FROM tracks t JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
			WHERE t.asset_id=a.id AND t.confidence<?4))
		ORDER BY COALESCE(a.start_at,a.ingested_at) DESC LIMIT ?5`, in.Camera, from, to, in.BelowConfidence, in.Limit); err != nil {
		return 0, err
	}
	queued := 0
	for _, id := range ids {
		for _, p := range in.Processors {
			err := c.Reprocess(ctx, actor, id, []string{p})
			if errors.Is(err, ErrForbidden) || errors.Is(err, ErrConflict) {
				continue
			} else if err != nil {
				return queued, err
			}
			queued++
		}
	}
	return queued, nil
}

// ProcessorInfo is one entry of the registry: what is configured and what has
// actually produced stored results.
type ProcessorInfo struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	ModelRev   string `json:"model_rev"`
	ConfigHash string `json:"config_hash"`
	Used       []struct {
		Version  string `json:"version"`
		ModelRev string `json:"model_rev"`
		Current  int    `json:"current_results"`
		Old      int    `json:"old_results"`
	} `json:"used"`
}

// Processors lists the registry.
func (c *Core) Processors(ctx context.Context) ([]ProcessorInfo, error) {
	out := []ProcessorInfo{}
	for _, name := range processorNames {
		p, ok, err := c.processor(ctx, c.DB.Read, name)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		info := ProcessorInfo{Name: name, Version: p.Version, ModelRev: p.ModelRev, ConfigHash: c.Cfg.ProcessorHash(name)}
		if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
			info.Used = append(info.Used, struct {
				Version  string `json:"version"`
				ModelRev string `json:"model_rev"`
				Current  int    `json:"current_results"`
				Old      int    `json:"old_results"`
			}{})
			u := &info.Used[len(info.Used)-1]
			return r.Scan(&u.Version, &u.ModelRev, &u.Current, &u.Old)
		}, `SELECT version,model_rev,sum(status='current'),sum(status<>'current') FROM processor_runs WHERE processor=? GROUP BY 1,2 ORDER BY 1,2`, name); err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

// Metrics returns operational gauges. Labels are fixed vocabulary, never names.
func (c *Core) Metrics(ctx context.Context) ([]Metric, error) {
	out := []Metric{}
	add := func(name, query string, labels ...string) error {
		return each(ctx, c.DB.Read, func(r *sql.Rows) error {
			m := Metric{Name: name, Labels: map[string]string{}}
			values := make([]string, len(labels))
			dest := []any{}
			for i := range values {
				dest = append(dest, &values[i])
			}
			if err := r.Scan(append(dest, &m.Value)...); err != nil {
				return err
			}
			for i, l := range labels {
				m.Labels[l] = values[i]
			}
			out = append(out, m)
			return nil
		}, query)
	}
	now := c.now()
	return out, errors.Join(
		add("hearthmind_jobs", "SELECT processor,state,count(*) FROM jobs GROUP BY 1,2", "processor", "state"),
		add("hearthmind_job_errors", "SELECT processor,COALESCE(error_class,''),count(*) FROM jobs WHERE state='PERMANENT_FAILURE' GROUP BY 1,2", "processor", "class"),
		add("hearthmind_job_attempts", "SELECT processor,sum(attempts) FROM jobs GROUP BY 1", "processor"),
		add("hearthmind_blocked_jobs", "SELECT processor,blocked_reason,count(*) FROM jobs WHERE state='PENDING' AND blocked_reason IS NOT NULL GROUP BY 1,2", "processor", "reason"),
		add("hearthmind_oldest_pending_seconds", "SELECT processor,max(0,"+strconv.FormatInt(now, 10)+"-min(created_at))/1000 FROM jobs WHERE state='PENDING' GROUP BY 1", "processor"),
		add("hearthmind_recordings", "SELECT state,count(*) FROM media_assets GROUP BY 1", "state"),
		add("hearthmind_recording_bytes", "SELECT state,sum(size_bytes) FROM media_assets GROUP BY 1", "state"),
		add("hearthmind_coverage_open", "SELECT kind,count(*) FROM coverage_records WHERE to_at IS NULL GROUP BY 1", "kind"),
		add("hearthmind_backup_last_success_seconds", "SELECT CAST(value AS INTEGER)/1000 FROM settings WHERE key='backup.last_ok'"),
	)
}

type Metric struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Value  int64             `json:"value"`
}

// Diagnostics is safe to hand to someone else: versions, counts and states only.
// No names, paths, addresses, identifiers or recorded content.
func (c *Core) Diagnostics(ctx context.Context, version string) (map[string]any, error) {
	sys, err := c.System(ctx, version)
	if err != nil {
		return nil, err
	}
	metrics, err := c.Metrics(ctx)
	if err != nil {
		return nil, err
	}
	procs, err := c.Processors(ctx)
	if err != nil {
		return nil, err
	}
	h, err := c.health(ctx)
	if err != nil {
		return nil, err
	}
	// Alert messages and volume names are operator text; keep codes and numbers.
	alerts := []string{}
	for _, a := range h.alerts {
		alerts = append(alerts, a.Severity+":"+a.Code)
	}
	volumes := []map[string]any{}
	for _, v := range h.volumes {
		volumes = append(volumes, map[string]any{"state": v.State, "free_bytes": v.FreeBytes, "total_bytes": v.TotalBytes})
	}
	modelStates := []string{}
	for _, m := range sys["models"].([]ModelStatus) {
		modelStates = append(modelStates, m.Role+":"+m.Status)
	}
	var cameras, schema int
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM cameras),(SELECT max(version_id) FROM goose_db_version)").Scan(&cameras, &schema); err != nil {
		return nil, err
	}
	return map[string]any{
		"version": version, "schema": schema, "generated_at": time.Now().UTC().Format(time.RFC3339),
		"cameras": cameras, "alerts": alerts, "volumes": volumes, "models": modelStates,
		"processors": procs, "metrics": metrics,
	}, nil
}
