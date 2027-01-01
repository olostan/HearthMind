package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/olostan/HearthMind/internal/evidence"
)

// Meta is the source-neutral envelope of one spool bundle.
type Meta struct {
	Schema        int            `json:"schema"`
	BundleID      string         `json:"bundle_id"`
	Provider      string         `json:"provider"`
	Namespace     string         `json:"namespace"`
	CameraRef     string         `json:"camera_ref"`
	EventID       *string        `json:"event_id"`
	EventKind     string         `json:"event_kind"`
	SourceTime    *string        `json:"source_time"`
	Start         *string        `json:"start"`
	TimeBasis     string         `json:"time_basis"`
	UncertaintyMS *int64         `json:"time_uncertainty_ms"`
	DurationMS    *int64         `json:"duration_ms"`
	MediaFile     string         `json:"media_file"`
	SHA256        string         `json:"sha256"`
	Size          int64          `json:"size"`
	DownloadedAt  string         `json:"downloaded_at"`
	Extra         map[string]any `json:"extra"`
}

type Receipt struct {
	Schema   int     `json:"schema"`
	BundleID string  `json:"bundle_id"`
	Status   string  `json:"status"` // stored | duplicate | rejected
	AssetID  *string `json:"asset_id"`
	SHA256   string  `json:"sha256"`
	Reason   *string `json:"reason"`
	At       string  `json:"at"`
}

var (
	bundleRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	mediaRe  = regexp.MustCompile(`^media\.(mp4|mov|mkv|webm)$`)
	shaRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// errDeferred leaves a bundle in the spool to be retried later.
var errDeferred = errors.New("ingest deferred")

// IngestSpool consumes every ready bundle. It returns the receipts written and
// the first reason any bundle had to stay behind.
func (c *Core) IngestSpool(ctx context.Context) ([]Receipt, error) {
	pause, err := c.Pause(ctx)
	if err != nil || pause == "ingest" {
		return nil, err
	}
	ready := filepath.Join(c.Cfg.SpoolDir, "ready")
	entries, err := os.ReadDir(ready)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []Receipt
	var firstErr error
	for _, e := range entries {
		if !e.IsDir() || !bundleRe.MatchString(e.Name()) {
			continue
		}
		r, err := c.ingestBundle(ctx, filepath.Join(ready, e.Name()), e.Name())
		if err != nil {
			c.Log.Warn("bundle not ingested", "bundle", e.Name(), "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, r)
	}
	return out, firstErr
}

func (c *Core) ingestBundle(ctx context.Context, dir, name string) (Receipt, error) {
	// A committed receipt wins: the adapter just did not learn of it.
	var prior Receipt
	var asset, reason sql.NullString
	err := c.DB.Read.QueryRowContext(ctx, "SELECT status,asset_id,sha256,reason FROM ingest_receipts WHERE bundle_id=?", name).
		Scan(&prior.Status, &asset, &prior.SHA256, &reason)
	if err == nil {
		if asset.Valid {
			prior.AssetID = &asset.String
		}
		if reason.Valid {
			prior.Reason = &reason.String
		}
		prior.BundleID = name
		return c.finishBundle(dir, prior)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, err
	}

	var m Meta
	reject := func(why string) (Receipt, error) { return c.reject(ctx, dir, name, m.SHA256, why) }
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return reject("metadata missing")
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Schema != 1 || m.BundleID != name || m.Provider == "" ||
		m.CameraRef == "" || !mediaRe.MatchString(m.MediaFile) || !shaRe.MatchString(m.SHA256) || m.Size <= 0 {
		return reject("invalid metadata")
	}
	var start sql.NullInt64
	if m.Start != nil {
		ts, err := time.Parse(time.RFC3339Nano, *m.Start)
		if err != nil {
			return reject("invalid start time")
		}
		start = sql.NullInt64{Int64: ts.UnixMilli(), Valid: true}
	}
	cam, err := c.cameraForSource(ctx, m.Provider, m.CameraRef)
	if errors.Is(err, ErrNotFound) {
		return reject("unknown camera")
	} else if err != nil {
		return Receipt{}, err
	}
	if !cam.Policy.Capture {
		return reject("camera is not authorised for capture")
	}
	occurrence := ""
	if m.EventID != nil && *m.EventID != "" {
		occurrence = "id:" + *m.EventID
	} else {
		// No provider id: time plus content, never content alone.
		t := "unknown"
		if start.Valid {
			t = fmt.Sprint(start.Int64)
		} else if m.SourceTime != nil {
			t = *m.SourceTime
		}
		occurrence = "t:" + t + ":" + m.SHA256
	}
	revKey := strings.Join([]string{m.Provider, m.Namespace, cam.ID, occurrence}, "|")
	var revoked int
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT count(*) FROM revocations WHERE kind='event' AND key=?", revKey).Scan(&revoked); err != nil {
		return Receipt{}, err
	}
	if revoked > 0 {
		// Erased data must not come back: drop the bytes as well.
		if err := os.Remove(filepath.Join(dir, m.MediaFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Receipt{}, err
		}
		return c.reject(ctx, dir, name, m.SHA256, "erased earlier")
	}

	volume := c.Cfg.Volumes[0].Name
	free, _, err := c.Files.Free(volume)
	if err != nil {
		return Receipt{}, fmt.Errorf("%w: %w", errDeferred, err)
	}
	if free < uint64(c.Cfg.MinFreeBytes)+uint64(m.Size) {
		return Receipt{}, fmt.Errorf("%w: volume %s is below its reserved free space", errDeferred, volume)
	}
	eventID := stableID("event", revKey)
	assetID := stableID("asset", revKey, m.SHA256)
	day, stamp := "unknown", "unknown"
	if start.Valid {
		u := time.UnixMilli(start.Int64).UTC()
		day, stamp = u.Format("2006/01/02"), u.Format("20060102T150405Z")
	}
	key := fmt.Sprintf("library/%s/%s/%s_%s_%s%s", cam.Slug, day, stamp, cam.Slug, assetID[:8], filepath.Ext(m.MediaFile))

	f, err := os.Open(filepath.Join(dir, m.MediaFile))
	if err != nil {
		return reject("media missing")
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() != m.Size || !st.Mode().IsRegular() {
		return reject("size mismatch")
	}
	if li, err := os.Lstat(filepath.Join(dir, m.MediaFile)); err != nil || !li.Mode().IsRegular() {
		return reject("media is not a regular file")
	}
	// Publish the file durably before any database reference exists. A crash
	// here is replayed onto the same key.
	if _, _, err := c.Files.Put(volume, key, f, m.SHA256); err != nil {
		if errors.Is(err, evidence.ErrHashMismatch) {
			return reject("content hash mismatch")
		}
		return Receipt{}, fmt.Errorf("%w: %w", errDeferred, err)
	}

	rcpt := Receipt{BundleID: name, Status: "stored", SHA256: m.SHA256, AssetID: &assetID}
	err = c.tx(ctx, func(t *sql.Tx) error {
		// Re-check inside the writer: policy may have changed during the copy.
		now, err := camera(ctx, t, cam.ID)
		if err != nil {
			return err
		}
		if !now.Policy.Capture {
			return ErrForbidden
		}
		err = exec(ctx, t, `INSERT INTO source_events(id,provider,namespace,camera_id,occurrence_key,event_kind,start_at,source_time,time_basis,uncertainty_ms,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, eventID, m.Provider, m.Namespace, cam.ID, occurrence, m.EventKind, start, m.SourceTime, m.TimeBasis, m.UncertaintyMS, c.now())
		if err != nil {
			return err
		}
		r, err := t.ExecContext(ctx, `INSERT INTO media_assets(id,event_id,camera_id,sha256,size_bytes,duration_ms,start_at,volume,rel_key,metadata,ingested_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, assetID, eventID, cam.ID, m.SHA256, m.Size, m.DurationMS, start, volume, key, js(m.Extra), c.now())
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			rcpt.Status = "duplicate"
		} else {
			for _, p := range []string{"probe", "perceive"} {
				if err := c.enqueue(ctx, t, p, assetID, now, 0, priorities[p]); err != nil {
					return err
				}
			}
			if err := c.emit(ctx, t, "asset.created", assetID, cam.ID); err != nil {
				return err
			}
		}
		return exec(ctx, t, "INSERT INTO ingest_receipts(bundle_id,asset_id,status,sha256,received_at) VALUES(?,?,?,?,?)",
			name, assetID, rcpt.Status, m.SHA256, c.now())
	})
	if errors.Is(err, ErrForbidden) {
		_ = c.Files.Remove(volume, key)
		return reject("camera is not authorised for capture")
	} else if err != nil {
		return Receipt{}, err
	}
	return c.finishBundle(dir, rcpt)
}

func (c *Core) cameraForSource(ctx context.Context, provider, ref string) (Camera, error) {
	q := "SELECT " + cameraCols + " FROM cameras WHERE source_provider=? AND source_ref=?"
	cam, err := scanCamera(c.DB.Read.QueryRowContext(ctx, q, provider, ref))
	if errors.Is(err, ErrNotFound) && provider == "manual" {
		return camera(ctx, c.DB.Read, ref)
	}
	return cam, err
}

func (c *Core) writeReceipt(r Receipt) error {
	r.Schema, r.At = 1, c.At(c.now())
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return evidence.WriteFile(filepath.Join(c.Cfg.SpoolDir, "receipts", r.BundleID+".json"), b, 0o660)
}

// finishBundle acknowledges a durably stored bundle and only then removes it.
func (c *Core) finishBundle(dir string, r Receipt) (Receipt, error) {
	if err := c.writeReceipt(r); err != nil {
		return r, err
	}
	if r.Status == "rejected" {
		return r, c.quarantine(dir, r.BundleID)
	}
	return r, os.RemoveAll(dir)
}

func (c *Core) quarantine(dir, name string) error {
	dst := filepath.Join(c.Cfg.SpoolDir, "rejected", name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	_ = os.RemoveAll(dst)
	return os.Rename(dir, dst)
}

// reject quarantines a bundle without recording a receipt row, so that fixing
// the cause (for example authorising a camera) lets the same event come again.
func (c *Core) reject(ctx context.Context, dir, name, sha, why string) (Receipt, error) {
	r := Receipt{BundleID: name, Status: "rejected", SHA256: sha, Reason: &why}
	if err := c.tx(ctx, func(t *sql.Tx) error {
		return c.audit(ctx, t, "ingest", "bundle.rejected", map[string]any{"bundle": name, "reason": why})
	}); err != nil {
		return r, err
	}
	return c.finishBundle(dir, r)
}

// ImportFile wraps a local video into a spool bundle, so manual import follows
// exactly the same receipt semantics as a downloading adapter.
func (c *Core) ImportFile(src, cameraRef string, start *time.Time) (string, error) {
	ext := strings.ToLower(filepath.Ext(src))
	media := "media" + ext
	if !mediaRe.MatchString(media) {
		return "", invalid("supported video types: mp4, mov, mkv, webm")
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	sum, err := evidence.Sum(src)
	if err != nil {
		return "", err
	}
	st, err := in.Stat()
	if err != nil {
		return "", err
	}
	id := "manual-" + stableID("manual", cameraRef, sum, fmt.Sprint(start))
	m := Meta{Schema: 1, BundleID: id, Provider: "manual", Namespace: "local", CameraRef: cameraRef, EventKind: "manual",
		TimeBasis: "unknown", MediaFile: media, SHA256: sum, Size: st.Size(), DownloadedAt: c.At(c.now()), Extra: map[string]any{}}
	if start != nil {
		s := start.Format(time.RFC3339Nano)
		m.Start, m.TimeBasis = &s, "operator"
	}
	staging := filepath.Join(c.Cfg.SpoolDir, "staging", id)
	if err := os.MkdirAll(staging, 0o770); err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	out, err := os.Create(filepath.Join(staging, media))
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return "", err
	}
	if err := out.Sync(); err != nil {
		return "", err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	if err := evidence.WriteFile(filepath.Join(staging, "meta.json"), b, 0o640); err != nil {
		return "", err
	}
	ready := filepath.Join(c.Cfg.SpoolDir, "ready")
	if err := os.MkdirAll(ready, 0o770); err != nil {
		return "", err
	}
	if err := os.Rename(staging, filepath.Join(ready, id)); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return id, evidence.SyncDir(ready)
}

type scanReport struct {
	Schema     int     `json:"schema"`
	Provider   string  `json:"provider"`
	Namespace  string  `json:"namespace"`
	CameraRef  string  `json:"camera_ref"`
	ScannedAt  string  `json:"scanned_at"`
	WindowFrom string  `json:"window_from"`
	WindowTo   string  `json:"window_to"`
	Completed  bool    `json:"completed"`
	Error      *string `json:"error"`
	Events     []struct {
		EventID string `json:"event_id"`
		Start   string `json:"start"`
		State   string `json:"state"`
	} `json:"events"`
}

// IngestScans turns adapter enumeration reports into coverage records. A
// completed scan shows what the provider listed, not what happened at home.
func (c *Core) IngestScans(ctx context.Context) error {
	dir := filepath.Join(c.Cfg.SpoolDir, "scans")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var r scanReport
		from, to := time.Time{}, time.Time{}
		bad := json.Unmarshal(b, &r) != nil || r.Schema != 1
		if !bad {
			var e1, e2 error
			from, e1 = time.Parse(time.RFC3339Nano, r.WindowFrom)
			to, e2 = time.Parse(time.RFC3339Nano, r.WindowTo)
			bad = e1 != nil || e2 != nil || to.Before(from)
		}
		var cam Camera
		if !bad {
			cam, err = c.cameraForSource(ctx, r.Provider, r.CameraRef)
			bad = err != nil
		}
		if bad {
			c.Log.Warn("ignoring invalid scan report", "file", e.Name())
			if err := os.Remove(p); err != nil {
				return err
			}
			continue
		}
		if err := c.tx(ctx, func(t *sql.Tx) error { return c.applyScan(ctx, t, cam, r, from, to) }); err != nil {
			return err
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *Core) applyScan(ctx context.Context, t *sql.Tx, cam Camera, r scanReport, from, to time.Time) error {
	add := func(a, b int64, kind, reason string) error {
		return exec(ctx, t, "INSERT INTO coverage_records(camera_id,from_at,to_at,kind,reason,source,created_at) VALUES(?,?,?,?,?,'scan',?)",
			cam.ID, a, b, kind, reason, c.now())
	}
	// The newest scan of a window replaces what earlier scans said about it.
	if err := exec(ctx, t, "DELETE FROM coverage_records WHERE camera_id=? AND source='scan' AND from_at>=? AND to_at<=?",
		cam.ID, from.UnixMilli(), to.UnixMilli()); err != nil {
		return err
	}
	if !r.Completed {
		if err := setSetting(ctx, t, "adapter.last_error", js(map[string]any{"at": c.now(), "camera": cam.ID})); err != nil {
			return err
		}
		return add(from.UnixMilli(), to.UnixMilli(), "unavailable", "recording history could not be enumerated")
	}
	if err := add(from.UnixMilli(), to.UnixMilli(), "enumerated", "provider history listed"); err != nil {
		return err
	}
	for _, ev := range r.Events {
		if ev.State == "acknowledged" || ev.State == "ready" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, ev.Start)
		if err != nil {
			continue
		}
		if err := add(at.UnixMilli(), at.UnixMilli()+60_000, "gap", "listed recording not downloaded: "+ev.State); err != nil {
			return err
		}
	}
	if err := setSetting(ctx, t, "adapter.last_scan", fmt.Sprint(c.now())); err != nil {
		return err
	}
	return exec(ctx, t, "DELETE FROM settings WHERE key='adapter.last_error'")
}
