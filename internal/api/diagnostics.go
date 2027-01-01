package api

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Check is one line of the system check. The web app words it from ID and Code.
type Check struct {
	ID     string         `json:"id"`
	Code   string         `json:"code"`
	Status string         `json:"status"` // ok | warn | fail | info
	Params map[string]any `json:"params,omitempty"`
	Fix    string         `json:"fix,omitempty"` // a web route, or "retry"
}

func memoryGiB() int {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemTotal:" {
			kb, _ := strconv.Atoi(f[1])
			return (kb + 1<<19) >> 20
		}
	}
	return 0
}

func (s *Server) diagnostics(ctx context.Context) ([]Check, error) {
	c := s.Core
	out := []Check{}
	add := func(id, status, code, fix string, params map[string]any) {
		out = append(out, Check{ID: id, Code: code, Status: status, Fix: fix, Params: params})
	}
	o, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	add("database", "ok", "database.ok", "", nil)
	for _, v := range c.Cfg.Volumes {
		free, _, err := c.Files.Free(v.Name)
		switch {
		case err != nil:
			add("storage", "fail", "storage.missing", "", map[string]any{"name": v.Name, "path": v.Path})
		case free < uint64(c.Cfg.MinFreeBytes):
			add("storage", "fail", "storage.full", "/privacy", map[string]any{"name": v.Name, "gb": free >> 30})
		default:
			add("storage", "ok", "storage.ok", "", map[string]any{"name": v.Name, "gb": free >> 30, "path": v.Path})
		}
	}
	// The worker asks for work every few seconds.
	if o.WorkerSeenMS > 0 && c.Now().Sub(time.UnixMilli(o.WorkerSeenMS)) < 5*time.Minute {
		add("worker", "ok", "worker.ok", "", nil)
	} else {
		add("worker", "fail", "worker.silent", "", nil)
	}
	switch {
	case o.Failed > 0:
		add("jobs", "fail", "jobs.failed", "retry", map[string]any{"n": o.Failed})
	case len(o.Blocked) > 0:
		for reason, n := range o.Blocked {
			add("jobs", "warn", "jobs.blocked", "/system", map[string]any{"n": n, "reason": reason})
		}
	case o.OldestPending > 1800:
		add("jobs", "warn", "jobs.slow", "/system", map[string]any{"n": o.Pending, "minutes": o.OldestPending / 60})
	default:
		add("jobs", "ok", "jobs.ok", "", map[string]any{"n": o.Pending})
	}
	if c.Embedder == nil {
		add("search", "info", "search.words", "", nil)
	} else {
		ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if _, _, err := c.Embedder.Embed(ectx, []string{"health"}); err != nil {
			add("search", "warn", "search.down", "", nil)
		} else {
			add("search", "ok", "search.ok", "", nil)
		}
	}
	var ring ringStatus
	switch err := s.ringDo(ctx, "GET", "/status", nil, &ring); {
	case err != nil:
		add("ring", "warn", "ring.down", "/setup", nil)
	case !ring.Authenticated:
		add("ring", "warn", "ring.signin", "/setup", nil)
	case len(ring.Allowed) == 0:
		add("ring", "warn", "ring.nocameras", "/setup", nil)
	case ring.Blocked != "" || ring.Status == "degraded":
		add("ring", "warn", "ring.trouble", "/setup", map[string]any{"status": ring.Status})
	default:
		add("ring", "ok", "ring.ok", "/setup", map[string]any{"n": len(ring.Allowed)})
	}
	cameras, err := c.Cameras(ctx)
	if err != nil {
		return nil, err
	}
	if len(cameras) == 0 {
		add("cameras", "warn", "cameras.none", "/setup", nil)
	}
	for _, cam := range cameras {
		p := map[string]any{"name": cam.Name, "days": cam.RetainDays}
		switch {
		case !cam.Policy.Capture || !cam.Policy.Analysis:
			add("cameras", "warn", "camera.off", "/privacy", p)
		case !cam.Policy.Identity:
			add("cameras", "warn", "camera.noidentity", "/privacy", p)
		default:
			add("cameras", "ok", "camera.ok", "/privacy", p)
		}
		if cam.Policy.Capture && cam.RetainDays == 0 {
			add("retention", "info", "retention.forever", "/privacy", p)
		}
	}
	switch {
	case o.BackupDir == "":
		add("backup", "warn", "backup.off", "/setup", nil)
	case o.BackupStatus == "failed":
		add("backup", "fail", "backup.failed", "/setup", nil)
	case o.BackupOKMS == 0:
		add("backup", "info", "backup.waiting", "", map[string]any{"path": o.BackupDir})
	default:
		add("backup", "ok", "backup.ok", "", map[string]any{"path": o.BackupDir})
	}
	if o.People == 0 {
		add("people", "warn", "people.none", "/people", nil)
	} else {
		add("people", "ok", "people.ok", "/people", map[string]any{"n": o.People, "clips": o.Recognised})
	}
	_, gpu := os.Stat("/dev/nvidia0")
	code := "hardware.cpu"
	if gpu == nil {
		code = "hardware.gpuidle"
	}
	add("hardware", "info", code, "", map[string]any{"cpus": runtime.NumCPU(), "gb": memoryGiB()})
	if err := c.Gateway.Ready(ctx, c.Cfg.ModelServer.Describe, true); err != nil {
		add("describe", "info", "describe.off", "", nil)
	} else {
		add("describe", "ok", "describe.ok", "", nil)
	}
	return out, nil
}

func (s *Server) setupRoutes(user, admin func(string, handler)) {
	c := s.Core
	admin("GET /api/v1/diagnostics", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(s.diagnostics(r.Context()))
	})
	admin("POST /api/v1/diagnostics/retry", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		n, err := c.RetryFailed(r.Context(), ses.user.ID)
		return map[string]any{"retried": n}, err
	})
	admin("GET /api/v1/models", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Models(r.Context()))
	})
	admin("PUT /api/v1/models", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Role string `json:"role"`
			Name string `json:"name"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return map[string]any{}, c.SelectModel(r.Context(), ses.user.ID, in.Role, in.Name)
	})
	user("GET /api/v1/overview", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		o, err := c.Overview(r.Context())
		return map[string]any{"clips": o.Clips, "analysed": o.Analysed, "pending": o.Pending, "failed": o.Failed,
			"people": o.People, "recognised": o.Recognised, "backup": o.BackupDir != ""}, err
	})
	admin("POST /api/v1/setup/backup", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Dir string `json:"dir"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		key, err := c.SetUpBackup(r.Context(), ses.user.ID, in.Dir)
		return map[string]string{"key": key}, err
	})
}
