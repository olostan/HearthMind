package core

// The administrator's choice between pinned models. The worker asks what was
// chosen and reloads; jobs carry the chosen model's revision.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/olostan/HearthMind/internal/config"
)

// Only roles with a real alternative are offered. The first is the default.
var modelRoles = []struct {
	Role, Processor string
	Names           []string
}{
	{"detector", "perceive", []string{"detector-rfdetr-nano", "detector-dfine-s"}},
	{"speech", "transcribe", []string{"speech-whisper-small", "speech-whisper-turbo"}},
}

type ModelOption struct {
	Name      string `json:"name"`
	SizeMB    int64  `json:"size_mb"`
	Installed bool   `json:"installed"`
}

type ModelRole struct {
	Role     string        `json:"role"`
	Selected string        `json:"selected"`
	Options  []ModelOption `json:"options"`
}

type lockEntry struct {
	Revision string `json:"revision"`
	Files    map[string]struct {
		Size int64 `json:"size"`
	} `json:"files"`
}

func (c *Core) catalog() (map[string]lockEntry, error) {
	if c.Cfg.ModelCatalog.Lock == "" {
		return nil, nil
	}
	b, err := os.ReadFile(c.Cfg.ModelCatalog.Lock)
	if err != nil {
		return nil, err
	}
	var lock struct {
		Models map[string]lockEntry `json:"models"`
	}
	return lock.Models, json.Unmarshal(b, &lock)
}

func (c *Core) installed(name string, e lockEntry) (mb int64, ok bool) {
	ok = len(e.Files) > 0
	var size int64
	for rel, f := range e.Files {
		size += f.Size
		st, err := os.Stat(filepath.Join(c.Cfg.ModelCatalog.Dir, name, filepath.FromSlash(rel)))
		ok = ok && err == nil && st.Size() == f.Size
	}
	return size / 1_000_000, ok
}

// configured is the model of a role named in the processor's configured revision.
func configured(rev, role string) string {
	for _, part := range strings.Split(rev, "+") {
		if strings.HasPrefix(part, role+"-") {
			name, _, _ := strings.Cut(part, "@")
			return name
		}
	}
	return ""
}

// processor is the configured processor with the administrator's model choice.
func (c *Core) processor(ctx context.Context, x q, name string) (config.Processor, bool, error) {
	p, ok := c.Cfg.Processors[name]
	if !ok {
		return p, false, nil
	}
	for _, r := range modelRoles {
		if r.Processor != name {
			continue
		}
		chosen, err := c.setting(ctx, x, "model."+r.Role, "")
		if err != nil || chosen == "" {
			return p, true, err
		}
		lock, err := c.catalog()
		if err != nil {
			return p, true, err
		}
		entry, known := lock[chosen]
		if !known || len(entry.Revision) < 12 {
			return p, true, nil
		}
		parts := strings.Split(p.ModelRev, "+")
		for i, part := range parts {
			if strings.HasPrefix(part, r.Role+"-") {
				parts[i] = chosen + "@" + entry.Revision[:12]
			}
		}
		p.ModelRev = strings.Join(parts, "+")
	}
	return p, true, nil
}

// Models lists the roles an administrator can choose a model for.
func (c *Core) Models(ctx context.Context) ([]ModelRole, error) {
	out := []ModelRole{}
	lock, err := c.catalog()
	if err != nil || lock == nil {
		return out, err
	}
	for _, r := range modelRoles {
		p, ok, err := c.processor(ctx, c.DB.Read, r.Processor)
		if err != nil || !ok {
			return out, err
		}
		role := ModelRole{Role: r.Role, Selected: configured(p.ModelRev, r.Role), Options: []ModelOption{}}
		for _, name := range r.Names {
			if e, known := lock[name]; known {
				mb, have := c.installed(name, e)
				role.Options = append(role.Options, ModelOption{Name: name, SizeMB: mb, Installed: have})
			}
		}
		out = append(out, role)
	}
	return out, nil
}

// ChosenModels is what the worker should load: only explicit choices.
func (c *Core) ChosenModels(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, r := range modelRoles {
		v, err := c.setting(ctx, c.DB.Read, "model."+r.Role, "")
		if err != nil {
			return nil, err
		}
		if v != "" {
			out[r.Role] = v
		}
	}
	return out, nil
}

// SelectModel switches a role to an installed model and moves queued work to it.
// Clips already processed keep their results until they are reprocessed.
func (c *Core) SelectModel(ctx context.Context, actor, role, name string) error {
	lock, err := c.catalog()
	if err != nil {
		return err
	}
	for _, r := range modelRoles {
		if r.Role != role || !slices.Contains(r.Names, name) {
			continue
		}
		if _, have := c.installed(name, lock[name]); !have {
			return invalid("that model is not downloaded")
		}
		return c.tx(ctx, func(t *sql.Tx) error {
			if err := setSetting(ctx, t, "model."+role, name); err != nil {
				return err
			}
			type queued struct {
				id, asset, camera string
				gen, prio         int
			}
			var list []queued
			if err := each(ctx, t, func(rows *sql.Rows) error {
				var j queued
				err := rows.Scan(&j.id, &j.asset, &j.camera, &j.gen, &j.prio)
				list = append(list, j)
				return err
			}, `SELECT j.id,j.asset_id,a.camera_id,j.reprocess_gen,j.priority FROM jobs j JOIN media_assets a ON a.id=j.asset_id
				WHERE j.processor=? AND j.state IN ('PENDING','RUNNING')`, r.Processor); err != nil {
				return err
			}
			for _, j := range list {
				if err := exec(ctx, t, "UPDATE jobs SET state='CANCELLED', lease_owner=NULL, finished_at=? WHERE id=?", c.now(), j.id); err != nil {
					return err
				}
				cam, err := camera(ctx, t, j.camera)
				if err != nil {
					return err
				}
				if err := c.enqueue(ctx, t, r.Processor, j.asset, cam, j.gen, j.prio); err != nil {
					return err
				}
			}
			return c.audit(ctx, t, actor, "model.select", map[string]any{"role": role, "model": name})
		})
	}
	return invalid("unknown model")
}
