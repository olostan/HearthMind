package core_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
)

func TestEncryptedBackupRestoreAndRetention(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ident := filepath.Join(dir, "identity")
	recipient, err := core.NewBackupKey(ident)
	ok(t, err)
	cfg := &config.Config{DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "db", "h.db"), MinFreeBytes: 1,
		Backup: config.Backup{Dir: filepath.Join(dir, "target"), Recipients: []string{recipient}, IncludeEvidence: true, KeepDaily: 2, KeepWeekly: 1}}
	cfg.Defaults()
	ok(t, cfg.Validate())
	d, err := db.Open(ctx, cfg.Database)
	ok(t, err)
	defer d.Close()
	ok(t, d.Migrate(ctx))
	c, err := core.New(cfg, d)
	ok(t, err)
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	ok(t, c.Files.Init("hot"))
	cam, err := c.CreateCamera(ctx, "t", core.Camera{Slug: "front", Name: "Front"})
	ok(t, err)
	_, err = c.UpdateCamera(ctx, "t", cam.ID, core.CameraPatch{Policy: map[string]bool{"capture": true}})
	ok(t, err)
	src := filepath.Join(dir, "a.mp4")
	ok(t, os.WriteFile(src, []byte("synthetic-private-marker"), 0o600))
	at := now.Add(-time.Hour)
	_, err = c.ImportFile(src, "front", &at)
	ok(t, err)
	_, err = c.IngestSpool(ctx)
	ok(t, err)

	ok(t, c.ScheduledBackup(ctx))
	ok(t, c.ScheduledBackup(ctx)) // already done today
	archives, err := filepath.Glob(filepath.Join(cfg.Backup.Dir, "*.tar.age"))
	ok(t, err)
	if len(archives) != 1 {
		t.Fatalf("archives: %v", archives)
	}
	blobs, err := filepath.Glob(filepath.Join(cfg.Backup.Dir, "evidence", "*.age"))
	ok(t, err)
	if len(blobs) != 1 {
		t.Fatalf("blobs: %v", blobs)
	}
	for _, f := range append(archives, blobs...) {
		b, err := os.ReadFile(f)
		ok(t, err)
		if containsAny(b, "synthetic-private-marker", "SQLite format") {
			t.Fatalf("%s is not encrypted", f)
		}
	}
	name, n, err := c.Drill(ctx, ident)
	ok(t, err)
	if n != 1 || name == "" {
		t.Fatal(name, n)
	}
	other := filepath.Join(dir, "other")
	_, err = core.NewBackupKey(other)
	ok(t, err)
	if _, _, err := c.Drill(ctx, other); err == nil {
		t.Fatal("a different key must not open the backup")
	}

	// A lost original comes back byte for byte.
	var vol, key, id string
	ok(t, d.Read.QueryRowContext(ctx, "SELECT id,volume,rel_key FROM media_assets").Scan(&id, &vol, &key))
	p, err := c.Files.Path(vol, key)
	ok(t, err)
	ok(t, os.Remove(p))
	restored, err := c.RestoreEvidence(ctx, ident)
	ok(t, err)
	_, problems, err := c.Verify(ctx, false)
	ok(t, err)
	if restored != 1 || len(problems) != 0 {
		t.Fatal(restored, problems)
	}

	// Nothing is evicted until the owner sets an age; pinned clips stay.
	now = now.AddDate(0, 0, 40)
	ok(t, c.ApplyRetention(ctx))
	state := func() (s string) {
		ok(t, d.Read.QueryRowContext(ctx, "SELECT state FROM media_assets").Scan(&s))
		return s
	}
	if state() != "available" {
		t.Fatal("evicted without a policy")
	}
	days := 30
	_, err = c.UpdateCamera(ctx, "t", cam.ID, core.CameraPatch{RetainDays: &days})
	ok(t, err)
	_, err = d.Write.ExecContext(ctx, "UPDATE jobs SET state='CANCELLED'")
	ok(t, err)
	ok(t, c.SetPinned(ctx, "t", id, true))
	ok(t, c.ApplyRetention(ctx))
	if state() != "available" {
		t.Fatal("pinned clip evicted")
	}
	ok(t, c.SetPinned(ctx, "t", id, false))
	ok(t, c.ApplyRetention(ctx))
	if state() != "evicted" {
		t.Fatal(state())
	}
	// The next backup drops the evicted original and keeps two daily archives.
	for range 3 {
		now = now.AddDate(0, 0, 1)
		_, err = c.RunBackup(ctx)
		ok(t, err)
	}
	blobs, _ = filepath.Glob(filepath.Join(cfg.Backup.Dir, "evidence", "*.age"))
	archives, _ = filepath.Glob(filepath.Join(cfg.Backup.Dir, "*.tar.age"))
	if len(blobs) != 0 || len(archives) != 2 {
		t.Fatal(blobs, archives)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func containsAny(b []byte, needles ...string) bool {
	for _, n := range needles {
		if bytes.Contains(b, []byte(n)) {
			return true
		}
	}
	return false
}
