package core_test

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
)

func faultWorld(t *testing.T) (*core.Core, *config.Config, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cfg := &config.Config{DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "db", "h.db"), MinFreeBytes: 1}
	cfg.Defaults()
	ok(t, cfg.Validate())
	d, err := db.Open(ctx, cfg.Database)
	ok(t, err)
	t.Cleanup(d.Close)
	ok(t, d.Migrate(ctx))
	c, err := core.New(cfg, d)
	ok(t, err)
	ok(t, c.Files.Init("hot"))
	cam, err := c.CreateCamera(ctx, "t", core.Camera{Slug: "front", Name: "Front"})
	ok(t, err)
	_, err = c.UpdateCamera(ctx, "t", cam.ID, core.CameraPatch{Policy: map[string]bool{"capture": true}})
	ok(t, err)
	return c, cfg, dir
}

func put(t *testing.T, path string, age time.Duration) string {
	t.Helper()
	ok(t, os.MkdirAll(filepath.Dir(path), 0o750))
	ok(t, os.WriteFile(path, []byte("x"), 0o600))
	at := time.Now().Add(-age)
	ok(t, os.Chtimes(path, at, at))
	return path
}

func gone(path string) bool { _, err := os.Stat(path); return os.IsNotExist(err) }

// The states a kill during completion or erasure leaves behind are cleaned up.
func TestRecoveryAfterInterruptedCompletionAndErasure(t *testing.T) {
	ctx := context.Background()
	c, cfg, dir := faultWorld(t)
	src := put(t, filepath.Join(dir, "a.mp4"), 0)
	at := time.Now().Add(-time.Hour)
	_, err := c.ImportFile(src, "front", &at)
	ok(t, err)
	r, err := c.IngestSpool(ctx)
	ok(t, err)
	id := *r[0].AssetID
	root := cfg.Volumes[0].Path

	published := put(t, filepath.Join(root, "derived", id, "job-1", "proxy.mp4"), 2*time.Hour)
	fresh := put(t, filepath.Join(root, "derived", id, "job-2", "proxy.mp4"), 0)
	receipt := put(t, filepath.Join(root, "receipts", "lost.jpg"), 2*time.Hour)
	upload := put(t, filepath.Join(cfg.DataDir, "staging", "dead-job-3", "thumbnail.jpg"), 0)
	ok(t, c.Recover(ctx))
	if !gone(published) || !gone(receipt) || !gone(upload) {
		t.Fatal("unreferenced files survived recovery")
	}
	if gone(fresh) {
		t.Fatal("a result still being published was removed")
	}
	// Erasure takes unreferenced files of that recording with it at once.
	ok(t, c.Erase(ctx, "t", id))
	if !gone(fresh) {
		t.Fatal("erasure left a derived file")
	}
}

// A write that fails half way (a full disk behaves the same) loses nothing and
// stores nothing partial.
func TestFailedEvidenceWriteKeepsTheBundle(t *testing.T) {
	ctx := context.Background()
	c, cfg, dir := faultWorld(t)
	src := filepath.Join(dir, "big.mp4")
	ok(t, os.WriteFile(src, make([]byte, 8<<20), 0o600))
	at := time.Now().Add(-time.Hour)
	_, err := c.ImportFile(src, "front", &at)
	ok(t, err)

	var old syscall.Rlimit
	ok(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old))
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	ok(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 6 << 20, Max: old.Max}))
	_, err = c.IngestSpool(ctx)
	ok(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old))
	if err == nil {
		t.Fatal("the write should have failed")
	}
	left, err := filepath.Glob(filepath.Join(cfg.Volumes[0].Path, "library", "*", "*", "*", "*", "*"))
	ok(t, err)
	if len(left) != 0 {
		t.Fatal("partial files:", left)
	}
	var n int
	ok(t, c.DB.Read.QueryRowContext(ctx, "SELECT count(*) FROM media_assets").Scan(&n))
	if n != 0 {
		t.Fatal("a row without a file")
	}

	r, err := c.IngestSpool(ctx)
	ok(t, err)
	if len(r) != 1 || r[0].Status != "stored" {
		t.Fatalf("%+v", r)
	}

	// Below the reserve nothing is taken in, and nothing is discarded.
	cfg.MinFreeBytes = 1 << 60
	ok(t, os.WriteFile(src, []byte("another"), 0o600))
	_, err = c.ImportFile(src, "front", &at)
	if err == nil {
		_, err = c.IngestSpool(ctx)
	}
	if err == nil {
		t.Fatal("ingested below the reserved space")
	}
}

// Originals move to another volume and still verify.
func TestMoveToAnotherVolume(t *testing.T) {
	ctx := context.Background()
	c, cfg, dir := faultWorld(t)
	archive := filepath.Join(dir, "archive")
	cfg.Volumes = append(cfg.Volumes, config.Volume{Name: "archive", Path: archive})
	c, err := core.New(cfg, c.DB)
	ok(t, err)
	ok(t, c.Files.Init("archive"))
	src := put(t, filepath.Join(dir, "a.mp4"), 0)
	at := time.Now().Add(-time.Hour)
	_, err = c.ImportFile(src, "front", &at)
	ok(t, err)
	_, err = c.IngestSpool(ctx)
	ok(t, err)
	n, err := c.MoveToVolume(ctx, "t", "archive", 10)
	ok(t, err)
	checked, problems, err := c.Verify(ctx, false)
	ok(t, err)
	if n != 1 || checked != 1 || len(problems) != 0 {
		t.Fatal(n, checked, problems)
	}
	left, err := filepath.Glob(filepath.Join(cfg.Volumes[0].Path, "library", "*", "*", "*", "*", "*"))
	ok(t, err)
	if len(left) != 0 {
		t.Fatal("source copies left:", left)
	}
}
