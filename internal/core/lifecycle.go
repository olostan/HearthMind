package core

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/olostan/HearthMind/internal/evidence"
)

type fileRef struct{ volume, key string }

func (c *Core) removeFiles(files []fileRef) {
	for _, f := range files {
		if err := c.Files.Remove(f.volume, f.key); err != nil {
			c.Log.Warn("derived file not removed yet", "error", err)
		}
	}
}

func files(ctx context.Context, x q, query string, args ...any) ([]fileRef, error) {
	var out []fileRef
	err := each(ctx, x, func(r *sql.Rows) error {
		var f fileRef
		err := r.Scan(&f.volume, &f.key)
		out = append(out, f)
		return err
	}, query, args...)
	return out, err
}

// invalidateCamera drops renditions made before a mask change and queues masked
// replacements. Originals stay as separately restricted evidence.
func (c *Core) invalidateCamera(ctx context.Context, t *sql.Tx, cam Camera) ([]fileRef, error) {
	const assets = "(SELECT id FROM media_assets WHERE camera_id=?)"
	drop, err := files(ctx, t, "SELECT volume,rel_key FROM derived_files WHERE asset_id IN "+assets, cam.ID)
	if err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		"DELETE FROM day_stories WHERE EXISTS(SELECT 1 FROM media_assets a WHERE a.camera_id=? AND instr(day_stories.paragraphs,a.id)>0)",
		"DELETE FROM derived_files WHERE asset_id IN " + assets,
		"DELETE FROM search_documents WHERE asset_id IN " + assets,
		"UPDATE processor_runs SET status='invalidated' WHERE status='current' AND asset_id IN " + assets,
	} {
		if err := exec(ctx, t, stmt, cam.ID); err != nil {
			return nil, err
		}
	}
	var ids []string
	if err := each(ctx, t, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		ids = append(ids, id)
		return err
	}, "SELECT id FROM media_assets WHERE camera_id=? AND state='available'", cam.ID); err != nil {
		return nil, err
	}
	for _, id := range ids {
		for _, p := range []string{"probe", "perceive"} {
			var gen int
			if err := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(reprocess_gen),-1)+1 FROM jobs WHERE asset_id=? AND processor=?", id, p).Scan(&gen); err != nil {
				return nil, err
			}
			if err := c.enqueue(ctx, t, p, id, cam, gen, 30); err != nil {
				return nil, err
			}
		}
	}
	return drop, nil
}

// ledger lines survive restoring an older database.
type ledgerEntry struct {
	Kind string `json:"kind"`
	Key  string `json:"key"`
}

func (c *Core) ledgerPath() string { return filepath.Join(c.Cfg.DataDir, "revocations.jsonl") }

func (c *Core) appendLedger(kind, key string) error {
	if err := os.MkdirAll(c.Cfg.DataDir, 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(c.ledgerPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(ledgerEntry{kind, key})
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// ReplayRevocations re-applies deletions recorded outside the database. It runs
// before the service answers any request.
func (c *Core) ReplayRevocations(ctx context.Context) error {
	f, err := os.Open(c.ledgerPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e ledgerEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue // a torn last line: that deletion never reported success
		}
		switch e.Kind {
		case "entity":
			var status string
			err := c.DB.Read.QueryRowContext(ctx, "SELECT status FROM entities WHERE id=?", e.Key).Scan(&status)
			if err == nil && status == "active" {
				if err := c.forget(ctx, "recovery", e.Key); err != nil {
					return err
				}
			}
		case "no_identify":
			if err := c.tx(ctx, func(t *sql.Tx) error {
				if err := exec(ctx, t, "UPDATE entities SET no_identify=1 WHERE id=?", e.Key); err != nil {
					return err
				}
				return exec(ctx, t, "DELETE FROM identity_samples WHERE entity_id=?", e.Key)
			}); err != nil {
				return err
			}
		case "receipt":
			if err := c.DeleteReceipt(ctx, "recovery", e.Key); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		case "event":
			parts := strings.SplitN(e.Key, "|", 4)
			if len(parts) != 4 {
				continue
			}
			if err := c.tx(ctx, func(t *sql.Tx) error {
				return exec(ctx, t, "INSERT OR IGNORE INTO revocations(kind,key,created_at) VALUES('event',?,?)", e.Key, c.now())
			}); err != nil {
				return err
			}
			var ids []string
			if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
				var id string
				err := r.Scan(&id)
				ids = append(ids, id)
				return err
			}, `SELECT a.id FROM media_assets a JOIN source_events s ON s.id=a.event_id
				WHERE s.provider=? AND s.namespace=? AND s.camera_id=? AND s.occurrence_key=? AND a.state<>'erased'`,
				parts[0], parts[1], parts[2], parts[3]); err != nil {
				return err
			}
			for _, id := range ids {
				if err := c.Erase(ctx, "recovery", id); err != nil {
					return err
				}
			}
		}
	}
	return sc.Err()
}

func (c *Core) truncateWAL(ctx context.Context) error {
	_, err := c.DB.Write.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// SetPinned protects a clip from eviction.
func (c *Core) SetPinned(ctx context.Context, actor, id string, pinned bool) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "UPDATE media_assets SET pinned=? WHERE id=? AND state<>'erased'", pinned, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return c.audit(ctx, t, actor, "asset.pin", map[string]any{"asset": id, "pinned": pinned})
	})
}

// Evict deletes the original media but keeps a tombstone and the derived
// history, which is then marked as having no playable evidence.
func (c *Core) Evict(ctx context.Context, actor, id string) error {
	err := c.tx(ctx, func(t *sql.Tx) error {
		var state string
		var pinned bool
		var running int
		err := t.QueryRowContext(ctx, "SELECT state,pinned,(SELECT count(*) FROM jobs WHERE asset_id=a.id AND state='RUNNING') FROM media_assets a WHERE id=?", id).
			Scan(&state, &pinned, &running)
		if err != nil {
			return ErrNotFound
		}
		if state == "evicted" {
			return nil
		}
		if state != "available" || pinned || running > 0 {
			return fmt.Errorf("%w: clip is pinned, being processed or unavailable", ErrConflict)
		}
		if err := exec(ctx, t, "UPDATE media_assets SET state='evict_pending' WHERE id=?", id); err != nil {
			return err
		}
		if err := exec(ctx, t, "UPDATE jobs SET state='CANCELLED' WHERE asset_id=? AND state='PENDING'", id); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "asset.evict", map[string]any{"asset": id})
	})
	if err != nil {
		return err
	}
	return c.finishRemoval(ctx, id)
}

// Erase destroys a clip and everything derived from it, and prevents the same
// source event from being imported again.
func (c *Core) Erase(ctx context.Context, actor, id string) error {
	var key string
	err := c.DB.Read.QueryRowContext(ctx, `SELECT s.provider||'|'||s.namespace||'|'||s.camera_id||'|'||s.occurrence_key
		FROM media_assets a JOIN source_events s ON s.id=a.event_id WHERE a.id=?`, id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if err := c.appendLedger("event", key); err != nil {
		return err
	}
	var derived []fileRef
	err = c.tx(ctx, func(t *sql.Tx) error {
		var err error
		derived, err = files(ctx, t, "SELECT volume,rel_key FROM derived_files WHERE asset_id=?", id)
		if err != nil {
			return err
		}
		for _, stmt := range []string{
			"INSERT OR IGNORE INTO revocations(kind,key,created_at) SELECT 'event',?2,0 WHERE ?1<>''",
			"UPDATE jobs SET state='CANCELLED', lease_owner=NULL WHERE asset_id=?1 AND state IN ('PENDING','RUNNING')",
			"DELETE FROM search_documents WHERE asset_id=?1",
			"DELETE FROM transcripts WHERE asset_id=?1",
			"DELETE FROM clip_descriptions WHERE asset_id=?1",
			"DELETE FROM day_stories WHERE instr(paragraphs,?1)>0",
			"DELETE FROM observations WHERE asset_id=?1",
			"DELETE FROM tracks WHERE asset_id=?1", // cascades vectors, samples, hypotheses
			"DELETE FROM derived_files WHERE asset_id=?1",
			"DELETE FROM episode_constraints WHERE asset_a=?1 OR asset_b=?1",
			"UPDATE media_assets SET state='erase_pending', metadata='{}', media_info='{}', pinned=0 WHERE id=?1",
		} {
			args := []any{id}
			if strings.Contains(stmt, "?2") {
				args = []any{id, key}
			}
			if err := exec(ctx, t, stmt, args...); err != nil {
				return err
			}
		}
		if err := purgeChat(ctx, t); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "asset.erase", map[string]any{"asset": id})
	})
	if err != nil {
		return err
	}
	c.removeFiles(derived)
	if err := c.finishRemoval(ctx, id); err != nil {
		return err
	}
	if err := c.sweepStaging(ctx); err != nil {
		return err
	}
	// The shared copy goes now, not at the next export pass.
	if err := c.SyncExport(ctx); err != nil {
		return err
	}
	if err := c.Reproject(ctx, id); err != nil {
		return err
	}
	return c.truncateWAL(ctx)
}

// finishRemoval completes a pending eviction or erasure; it is safe to repeat.
func (c *Core) finishRemoval(ctx context.Context, id string) error {
	var state, vol, key string
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT state,volume,rel_key FROM media_assets WHERE id=?", id).Scan(&state, &vol, &key); err != nil {
		return err
	}
	next := map[string]string{"evict_pending": "evicted", "erase_pending": "erased"}[state]
	if next == "" {
		return nil
	}
	if err := c.Files.Remove(vol, key); err != nil {
		return err // stays pending and unreadable until the volume returns
	}
	if state == "erase_pending" {
		if err := c.removeDerived(id); err != nil {
			return err
		}
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "UPDATE media_assets SET state=? WHERE id=?", next, id); err != nil {
			return err
		}
		return c.emit(ctx, t, "asset.updated", id, "")
	})
}

// Recover finishes interrupted removals and marks missing originals.
func (c *Core) Recover(ctx context.Context) error {
	var pending []string
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		pending = append(pending, id)
		return err
	}, "SELECT id FROM media_assets WHERE state IN ('evict_pending','erase_pending')"); err != nil {
		return err
	}
	var receipts []fileRef
	var receiptIDs []string
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id string
		var f fileRef
		err := r.Scan(&id, &f.volume, &f.key)
		receiptIDs, receipts = append(receiptIDs, id), append(receipts, f)
		return err
	}, "SELECT id,volume,rel_key FROM receipts WHERE state='erasing'"); err != nil {
		return err
	}
	for i, f := range receipts {
		if err := c.Files.Remove(f.volume, f.key); err != nil {
			c.Log.Warn("receipt removal still pending", "error", err)
			continue
		}
		if err := c.tx(ctx, func(t *sql.Tx) error { return exec(ctx, t, "DELETE FROM receipts WHERE id=?", receiptIDs[i]) }); err != nil {
			return err
		}
	}
	for _, id := range pending {
		if err := c.finishRemoval(ctx, id); err != nil {
			c.Log.Warn("removal still pending", "asset", id, "error", err)
		}
	}
	// Walking the volumes is only needed after a crash: at start, then rarely.
	if time.Since(c.lastSweep) < time.Hour {
		return nil
	}
	c.lastSweep = time.Now()
	return c.sweep(ctx)
}

// Verify compares every available original with its recorded hash. A volume
// that is not mounted is reported, not treated as data loss.
func (c *Core) Verify(ctx context.Context, markMissing bool) (checked int, problems []string, err error) {
	type row struct{ id, vol, key, sha string }
	var rows []row
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var x row
		err := r.Scan(&x.id, &x.vol, &x.key, &x.sha)
		rows = append(rows, x)
		return err
	}, "SELECT id,volume,rel_key,sha256 FROM media_assets WHERE state IN ('available','missing') ORDER BY id"); err != nil {
		return 0, nil, err
	}
	for _, x := range rows {
		path, err := c.Files.Path(x.vol, x.key)
		if err != nil {
			problems = append(problems, x.id+": volume unavailable")
			continue
		}
		sum, err := evidence.Sum(path)
		state := "available"
		switch {
		case errors.Is(err, fs.ErrNotExist):
			problems, state = append(problems, x.id+": file missing"), "missing"
		case err != nil:
			problems = append(problems, x.id+": unreadable")
			continue
		case sum != x.sha:
			problems, state = append(problems, x.id+": hash mismatch"), "missing"
		default:
			checked++
		}
		if markMissing {
			if err := c.tx(ctx, func(t *sql.Tx) error {
				return exec(ctx, t, "UPDATE media_assets SET state=? WHERE id=? AND state IN ('available','missing')", state, x.id)
			}); err != nil {
				return checked, problems, err
			}
		}
	}
	return checked, problems, nil
}

// MoveToVolume migrates originals: copy, verify, switch the pointer, then
// remove the source. Interrupting it loses nothing and it can be rerun.
func (c *Core) MoveToVolume(ctx context.Context, actor, target string, limit int) (moved int, err error) {
	if err := c.Files.Check(target); err != nil {
		return 0, err
	}
	type row struct{ id, vol, key, sha string }
	var rows []row
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var x row
		err := r.Scan(&x.id, &x.vol, &x.key, &x.sha)
		rows = append(rows, x)
		return err
	}, "SELECT id,volume,rel_key,sha256 FROM media_assets WHERE state='available' AND volume<>? ORDER BY start_at LIMIT ?", target, limit); err != nil {
		return 0, err
	}
	for _, x := range rows {
		f, err := c.Files.Open(x.vol, x.key)
		if err != nil {
			return moved, err
		}
		_, _, err = c.Files.Put(target, x.key, f, x.sha)
		f.Close()
		if err != nil {
			return moved, err
		}
		switched := false
		if err := c.tx(ctx, func(t *sql.Tx) error {
			r, err := t.ExecContext(ctx, "UPDATE media_assets SET volume=? WHERE id=? AND volume=? AND state='available'", target, x.id, x.vol)
			if err != nil {
				return err
			}
			n, _ := r.RowsAffected()
			switched = n == 1
			return nil
		}); err != nil {
			return moved, err
		}
		if !switched {
			// Erased or changed meanwhile: do not leave a copy behind.
			if err := c.Files.Remove(target, x.key); err != nil {
				return moved, err
			}
			continue
		}
		// A reader that already opened the old file keeps its handle.
		if err := c.Files.Remove(x.vol, x.key); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, c.tx(ctx, func(t *sql.Tx) error {
		return c.audit(ctx, t, actor, "volume.move", map[string]any{"target": target, "moved": moved})
	})
}

// SyncExport makes the shared folder match exactly what may be shared: clips of
// cameras with export permission, unmasked cameras only, with minimal sidecars.
// Anything else in the library view is removed.
func (c *Core) SyncExport(ctx context.Context) error {
	if c.Cfg.ExportDir == "" {
		return nil
	}
	c.exportMu.Lock()
	defer c.exportMu.Unlock()
	root := filepath.Join(c.Cfg.ExportDir, "library")
	type item struct{ vol, key, sidecar string }
	want := map[string]item{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id, vol, key, sha, slug string
		var start, dur sql.NullInt64
		if err := r.Scan(&id, &vol, &key, &sha, &slug, &start, &dur); err != nil {
			return err
		}
		side := map[string]any{"schema": 1, "asset_id": id, "camera": slug, "sha256": sha, "start": c.atPtr(start)}
		if dur.Valid {
			side["duration_ms"] = dur.Int64
		}
		want[strings.TrimPrefix(key, "library/")] = item{vol, key, js(side)}
		return nil
	}, `SELECT a.id,a.volume,a.rel_key,a.sha256,c.slug,a.start_at,a.duration_ms FROM media_assets a JOIN cameras c ON c.id=a.camera_id
		WHERE a.state='available' AND c.p_export=1 AND c.p_capture=1 AND c.masks='[]'`); err != nil {
		return err
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		media := rel
		if strings.HasSuffix(rel, ".json") {
			for k := range want {
				if strings.TrimSuffix(k, filepath.Ext(k))+".json" == rel {
					media = k
				}
			}
		}
		if _, ok := want[media]; !ok {
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// A complete snapshot, replaced atomically: consumers rebuild from it.
	names := make([]string, 0, len(want))
	for rel := range want {
		names = append(names, rel)
	}
	slices.Sort(names)
	var manifest strings.Builder
	for _, rel := range names {
		manifest.WriteString(want[rel].sidecar[:len(want[rel].sidecar)-1] + `,"path":` + js("library/"+rel) + "}\n")
	}
	if err := evidence.WriteFile(filepath.Join(c.Cfg.ExportDir, "manifest.jsonl"), []byte(manifest.String()), 0o440); err != nil {
		return err
	}
	for rel, it := range want {
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		src, err := c.Files.Path(it.vol, it.key)
		if err != nil {
			continue
		}
		if err := os.Link(src, dst); err != nil {
			f, err := os.Open(src)
			if err != nil {
				return err
			}
			b := evidence.New(map[string]string{"export": c.Cfg.ExportDir})
			if err := b.Init("export"); err != nil {
				f.Close()
				return err
			}
			_, _, err = b.Put("export", "library/"+rel, f, "")
			f.Close()
			if err != nil {
				return err
			}
		}
		side := strings.TrimSuffix(dst, filepath.Ext(dst)) + ".json"
		if err := evidence.WriteFile(side, []byte(it.sidecar), 0o440); err != nil {
			return err
		}
	}
	return nil
}

// ApplyRetention evicts originals older than the age their camera's owner
// chose. Pinned clips and clips still being processed are left alone.
func (c *Core) ApplyRetention(ctx context.Context) error {
	var ids []string
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		ids = append(ids, id)
		return err
	}, `SELECT a.id FROM media_assets a JOIN cameras c ON c.id=a.camera_id
		WHERE c.retain_days>0 AND a.state='available' AND a.pinned=0 AND a.ingested_at<?1-c.retain_days*86400000
		AND COALESCE(a.start_at,a.ingested_at)<?1-c.retain_days*86400000
		AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.asset_id=a.id AND j.state IN ('PENDING','RUNNING'))
		ORDER BY a.ingested_at LIMIT 100`, c.now()); err != nil {
		return err
	}
	for _, id := range ids {
		if err := c.Evict(ctx, "retention", id); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return nil
}
