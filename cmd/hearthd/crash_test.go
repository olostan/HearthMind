package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
)

// The service is SIGKILLed repeatedly while it ingests. Every accepted
// recording must end up stored exactly once, intact, with its job queued.
func TestKillDuringIngest(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the service")
	}
	ctx := context.Background()
	dir := t.TempDir()
	bin := filepath.Join(dir, "hearthd")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	listen := l.Addr().String()
	l.Close()
	cfgPath := filepath.Join(dir, "h.yaml")
	must(t, os.WriteFile(cfgPath, fmt.Appendf(nil, "database: %s/db/h.db\ndata_dir: %s\nlisten: %s\nmin_free_bytes: 1\n", dir, dir, listen), 0o600))
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(bin, append([]string{"-config", cfgPath}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("camera", "add", "front", "Front")
	run("camera", "allow", "front", "capture", "analysis")

	const clips = 150
	cfg, err := config.Load(cfgPath)
	must(t, err)
	d, err := db.Open(ctx, cfg.Database)
	must(t, err)
	c, err := core.New(cfg, d)
	must(t, err)
	at := time.Now().Add(-time.Hour)
	for i := range clips {
		src := filepath.Join(dir, "src.mp4")
		// Large enough that copying and hashing take measurable time.
		body := make([]byte, 256<<10)
		copy(body, fmt.Sprintf("clip %d", i))
		must(t, os.WriteFile(src, body, 0o600))
		start := at.Add(time.Duration(i) * time.Second)
		_, err := c.ImportFile(src, "front", &start)
		must(t, err)
	}
	count := func(query string) (n int) {
		must(t, d.Read.QueryRowContext(ctx, query).Scan(&n))
		return n
	}

	kills := 0
	for deadline := time.Now().Add(2 * time.Minute); count("SELECT count(*) FROM media_assets") < clips; {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d stored", count("SELECT count(*) FROM media_assets"), clips)
		}
		cmd := exec.Command(bin, "-config", cfgPath, "serve")
		must(t, cmd.Start())
		time.Sleep(time.Duration(30+rand.IntN(250)) * time.Millisecond)
		must(t, cmd.Process.Kill())
		_ = cmd.Wait()
		kills++
	}
	// One clean pass removes anything a kill left between commit and cleanup.
	_, err = c.IngestSpool(ctx)
	must(t, err)
	must(t, c.Recover(ctx))
	d.Close()
	d, err = db.Open(ctx, cfg.Database)
	must(t, err)
	defer d.Close()

	for query, want := range map[string]int{
		"SELECT count(*) FROM media_assets":                           clips,
		"SELECT count(DISTINCT sha256) FROM media_assets":             clips,
		"SELECT count(*) FROM jobs WHERE processor='probe'":           clips,
		"SELECT count(*) FROM jobs GROUP BY idem_key ORDER BY 1 DESC": 1,
	} {
		if got := count(query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	if left, err := os.ReadDir(filepath.Join(cfg.SpoolDir, "ready")); err != nil || len(left) != 0 {
		t.Errorf("bundles left in spool: %d (%v)", len(left), err)
	}
	must(t, db.Verify(ctx, cfg.Database))
	run("verify")
	t.Logf("%d kills", kills)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
