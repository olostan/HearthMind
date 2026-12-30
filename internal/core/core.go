// Package core is the authoritative household domain: policy, ingest, jobs,
// revisions, projections and typed queries. It is the only writer of state.
package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/olostan/HearthMind/internal/compute"
	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/db"
	"github.com/olostan/HearthMind/internal/evidence"
	"github.com/olostan/HearthMind/internal/models"
	"github.com/olostan/HearthMind/internal/push"
)

// Error kinds mapped to HTTP statuses by the API.
var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("not permitted by policy")
	ErrConflict  = errors.New("conflict")
	ErrInvalid   = errors.New("invalid request")
	ErrStale     = errors.New("stale job generation")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

type Core struct {
	// Deferred is set by a running server: earlier sightings are looked at again
	// in the background (RecheckPending) instead of inside the request.
	Deferred bool

	DB       *db.DB
	Cfg      *config.Config
	Files    *evidence.Store
	Gateway  *models.Gateway
	Cloud    *models.Cloud // nil unless configured
	Embedder *models.Embedder
	OCR      *models.OCR
	Compute  compute.Coordinator
	Push     *push.Sender // nil unless enabled
	Log      *slog.Logger
	Now      func() time.Time
	Loc      *time.Location

	lastAsset sync.Map // chat session → last cited asset; never persisted

	exportMu  sync.Mutex
	lastSweep time.Time // only the housekeeping loop and startup use it
	storyHeld sync.Map  // day -> time.Time of a failed automatic story

	doubtMu  sync.Mutex
	doubtKey uint64 // of the labels the doubts were found in
	doubts   []ReviewItem

	trainMu   sync.Mutex
	trained   map[string]*classifier // by model revision; rebuilt when samples change
	trainedAt map[string]time.Time
	training  map[string]bool
}

// New wires the core from configuration. The database must be migrated.
func New(cfg *config.Config, d *db.DB) (*Core, error) {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, err
	}
	vols := map[string]string{}
	for _, v := range cfg.Volumes {
		vols[v.Name] = v.Path
	}
	var coord compute.Coordinator = &compute.None{}
	if cfg.Compute.Coordinator == "resource-leased" {
		coord = &compute.Leased{URL: cfg.Compute.URL, Owner: cfg.Compute.Owner}
	}
	c := &Core{DB: d, Cfg: cfg, Files: evidence.New(vols), Compute: coord, Log: slog.Default(), Now: time.Now, Loc: loc}
	gw := &models.Gateway{URL: cfg.ModelServer.URL, Trusted: cfg.ModelServer.Trusted, Resource: cfg.Compute.Resources["model_server"], Compute: coord}
	if cfg.ModelServer.DescribeParallel > 1 {
		gw.Share = cfg.Compute.MaxHold.Std()
	}
	if f := cfg.ModelServer.APIKeyFile; f != "" {
		key, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("model_server.api_key_file: %w", err)
		}
		gw.APIKey = strings.TrimSpace(string(key))
	}
	c.Gateway = gw
	if cl := cfg.Cloud; cl.URL != "" {
		key, err := os.ReadFile(cl.APIKeyFile)
		if err != nil {
			return nil, fmt.Errorf("cloud.api_key_file: %w", err)
		}
		c.Cloud = &models.Cloud{URL: cl.URL, Model: cl.Model, APIKey: strings.TrimSpace(string(key))}
	}
	if cfg.Push.Enabled {
		if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
			return nil, err
		}
		if c.Push, err = push.New(filepath.Join(cfg.DataDir, "vapid.key"), cfg.Push.Contact, cfg.Push.AllowedHosts); err != nil {
			return nil, err
		}
	}
	if cfg.Embedding.URL != "" {
		c.Embedder = &models.Embedder{URL: cfg.Embedding.URL, Model: cfg.Embedding.Model}
		c.OCR = &models.OCR{URL: cfg.Embedding.URL}
	}
	return c, nil
}

// q is satisfied by *sql.DB and *sql.Tx.
type q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// tx runs fn in the single writer transaction. fn must not do network, model or
// media IO, and must only use the transaction it is given.
func (c *Core) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	t, err := c.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	// Writes are serialised, so a long one stalls workers and the web UI.
	defer func(start time.Time) {
		if d := time.Since(start); d > slowWrite {
			slog.Warn("slow database write", "ms", d.Milliseconds(), "from", callers())
		}
	}(time.Now())
	if err := fn(t); err != nil {
		return err
	}
	return t.Commit()
}

const slowWrite = time.Second

// callers names the functions that led to the caller's caller, for the log.
func callers() string {
	pcs := make([]uintptr, 8)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	var names []string
	for {
		f, more := frames.Next()
		if strings.Contains(f.Function, "HearthMind") {
			names = append(names, f.Function[strings.LastIndex(f.Function, "/")+1:])
		}
		if !more || len(names) == 3 {
			return strings.Join(names, " < ")
		}
	}
}

func exec(ctx context.Context, x q, query string, args ...any) error {
	_, err := x.ExecContext(ctx, query, args...)
	return err
}

// each runs a query and calls scan for every row, closing the cursor.
func each(ctx context.Context, x q, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := x.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (c *Core) now() int64 { return c.Now().UnixMilli() }

// At renders a stored timestamp in the household time zone.
func (c *Core) At(ms int64) string { return time.UnixMilli(ms).In(c.Loc).Format(time.RFC3339) }

func (c *Core) atPtr(v sql.NullInt64) *string {
	if !v.Valid {
		return nil
	}
	s := c.At(v.Int64)
	return &s
}

// NewID returns a random UUIDv4.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return formatUUID(b)
}

// stableID derives a repeatable UUID so that replayed work reuses its identity.
func stableID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s|", len(p), p)
	}
	var b [16]byte
	copy(b[:], h.Sum(nil))
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	s := hex.EncodeToString(b[:])
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

func hashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

func randomToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func unjs(s string, v any) error { return json.Unmarshal([]byte(s), v) }

func js(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (c *Core) audit(ctx context.Context, x q, actor, action string, detail map[string]any) error {
	return exec(ctx, x, "INSERT INTO audit_log(at,actor,action,detail) VALUES(?,?,?,?)", c.now(), actor, action, js(detail))
}

func (c *Core) emit(ctx context.Context, x q, typ, ref, camera string) error {
	var cam any
	if camera != "" {
		cam = camera
	}
	return exec(ctx, x, "INSERT INTO outbox_events(at,type,ref,camera_id) VALUES(?,?,?,?)", c.now(), typ, ref, cam)
}

func (c *Core) setting(ctx context.Context, x q, key, def string) (string, error) {
	var v string
	err := x.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	return v, err
}

func setSetting(ctx context.Context, x q, key, value string) error {
	return exec(ctx, x, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, value)
}
