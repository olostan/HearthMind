// Command hearthd is the HearthMind core service and operator tool.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/term"

	"github.com/olostan/HearthMind/internal/api"
	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
	"github.com/olostan/HearthMind/internal/evidence"
)

var version = "dev"

const usage = `usage: hearthd [-config FILE] <command>

  serve                                run the service
  init                                 create directories, volumes and the database; migrate
  doctor                               check configuration, storage, database and models
  diagnostics FILE                     write a report without household content
  lan-cert DIR                         create a self-signed home-network certificate
  user set NAME admin|adult            create or reset an account (password on stdin)
  camera add SLUG NAME [-provider P] [-ref R] [-location L]
  camera allow SLUG PERMISSION[=false]...   capture analysis identity audio describe export cloud_text
  camera list
  worker token NAME                    create or rotate a worker token (printed once)
  worker revoke NAME
  import SLUG FILE... [-start RFC3339] import local videos
  backup FILE                          consistent database snapshot while running
  restore FILE                         replace the database (service must be stopped)
  backup-key FILE                      create a backup identity; prints the recipient
  backup-run                           make an encrypted backup now
  backup-drill IDENTITY                prove the newest encrypted backup restores
  restore-archive FILE IDENTITY        restore an encrypted backup (service stopped)
  restore-evidence IDENTITY            copy missing originals back from the backup
  verify [-mark]                       check every original against its hash
  volume init NAME | volume move NAME  initialise a volume, or move originals onto it
  version
`

func main() {
	cfgPath := flag.String("config", envOr("HEARTHMIND_CONFIG", "/etc/hearthmind/hearthmind.yaml"), "configuration file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *cfgPath, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "hearthd:", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

var errUsage = errors.New("unknown command; run with -h")

func run(ctx context.Context, cfgPath string, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "version" {
		fmt.Println(version)
		return nil
	}
	if args[0] == "backup-key" {
		if len(args) != 2 {
			return errUsage
		}
		recipient, err := core.NewBackupKey(args[1])
		if err == nil {
			fmt.Printf("recipient: %s\nKeep %s off this machine as well; without it no backup can be read.\n", recipient, args[1])
		}
		return err
	}
	if args[0] == "lan-cert" {
		if len(args) != 2 {
			return errUsage
		}
		return homeCert(args[1])
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if args[0] == "restore-archive" {
		if len(args) != 3 {
			return errUsage
		}
		work, err := os.MkdirTemp("", "hearthmind-restore-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		if err := core.Unpack(args[1], args[2], work); err != nil {
			return err
		}
		if err := restore(ctx, cfg, filepath.Join(work, "hearthmind.db")); err != nil {
			return err
		}
		return (&core.Core{Cfg: cfg}).MergeLedger(filepath.Join(work, "revocations.jsonl"))
	}
	if args[0] == "restore" {
		if len(args) != 2 {
			return errUsage
		}
		return restore(ctx, cfg, args[1])
	}
	d, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return err
	}
	defer d.Close()
	if args[0] == "init" || args[0] == "serve" {
		if err := migrate(ctx, d); err != nil {
			return err
		}
	}
	c, err := core.New(cfg, d)
	if err != nil {
		return err
	}
	switch cmd := strings.Join(args[:min(2, len(args))], " "); {
	case args[0] == "init":
		return initialise(c)
	case args[0] == "serve":
		return serve(ctx, c)
	case args[0] == "backup-run":
		path, err := c.RunBackup(ctx)
		if err == nil {
			fmt.Println("encrypted backup written:", path)
		}
		return err
	case args[0] == "backup-drill" && len(args) == 2:
		name, n, err := c.Drill(ctx, args[1])
		if err == nil {
			fmt.Printf("%s decrypts and passes integrity checks; %d recordings\n", name, n)
		}
		return err
	case args[0] == "restore-evidence" && len(args) == 2:
		n, err := c.RestoreEvidence(ctx, args[1])
		fmt.Printf("restored %d originals\n", n)
		return err
	case args[0] == "diagnostics" && len(args) == 2:
		d, err := c.Diagnostics(ctx, version)
		if err != nil {
			return err
		}
		b, err := json.MarshalIndent(d, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(args[1], append(b, '\n'), 0o600)
	case args[0] == "pause":
		return pause(ctx, c, args[1:])
	case args[0] == "resume":
		err := c.Unhold(ctx)
		if err == nil {
			fmt.Println("model work resumed")
		}
		return err
	case args[0] == "rematch":
		return c.Rematch(ctx)
	case args[0] == "doctor":
		return doctor(ctx, c)
	case cmd == "user set" && len(args) == 4:
		var pw string
		fmt.Fprint(os.Stderr, "password (10+ characters): ")
		if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
			b, err := term.ReadPassword(fd) // not echoed
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return err
			}
			pw = string(b)
		} else if _, err := fmt.Scanln(&pw); err != nil {
			return errors.New("no password given (spaces are not supported here)")
		}
		return c.CreateUser(ctx, args[2], args[3], pw)
	case cmd == "camera add" && len(args) >= 4:
		fs := flag.NewFlagSet("camera add", flag.ContinueOnError)
		provider, ref, loc := fs.String("provider", "manual", ""), fs.String("ref", "", ""), fs.String("location", "", "")
		if err := fs.Parse(args[4:]); err != nil {
			return err
		}
		_, err := c.CreateCamera(ctx, "operator", core.Camera{Slug: args[2], Name: args[3], SourceProvider: *provider, SourceRef: *ref, Location: *loc})
		return err
	case cmd == "camera allow" && len(args) >= 4:
		p := map[string]bool{}
		for _, a := range args[3:] {
			k, v, _ := strings.Cut(a, "=")
			p[k] = v != "false"
		}
		cam, err := c.UpdateCamera(ctx, "operator", args[2], core.CameraPatch{Policy: p})
		if err == nil {
			fmt.Printf("%s: %+v\n", cam.Slug, cam.Policy)
		}
		return err
	case cmd == "camera list":
		cams, err := c.Cameras(ctx)
		for _, cam := range cams {
			fmt.Printf("%-20s %-8s ref=%-16s %+v\n", cam.Slug, cam.SourceProvider, cam.SourceRef, cam.Policy)
		}
		return err
	case cmd == "worker token" && len(args) == 3:
		t, err := c.CreateWorker(ctx, args[2])
		if err == nil {
			fmt.Println(t)
		}
		return err
	case cmd == "worker revoke" && len(args) == 3:
		return c.RevokeWorker(ctx, args[2])
	case args[0] == "import" && len(args) >= 3:
		return importFiles(ctx, c, args[1], args[2:])
	case args[0] == "backup" && len(args) == 2:
		dst, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		if err := d.Backup(ctx, dst); err != nil {
			return err
		}
		if err := db.Verify(ctx, dst); err != nil {
			return err
		}
		fmt.Println("database backed up and verified:", dst)
		fmt.Println("not included: evidence volumes, configuration, secrets,", filepath.Join(cfg.DataDir, "revocations.jsonl"))
		return nil
	case args[0] == "verify":
		n, problems, err := c.Verify(ctx, len(args) > 1 && args[1] == "-mark")
		for _, p := range problems {
			fmt.Println(p)
		}
		fmt.Printf("%d originals verified, %d problems\n", n, len(problems))
		if err == nil && len(problems) > 0 {
			err = errors.New("verification found problems")
		}
		return err
	case cmd == "volume init" && len(args) == 3:
		return c.Files.Init(args[2])
	case cmd == "volume move" && len(args) == 3:
		total := 0
		for {
			n, err := c.MoveToVolume(ctx, "operator", args[2], 500)
			total += n
			if err != nil || n == 0 {
				fmt.Printf("moved %d originals\n", total)
				return err
			}
		}
	}
	return errUsage
}

// migrate takes a verified backup before changing an existing schema.
func migrate(ctx context.Context, d *db.DB) error {
	pending, existing, err := d.Pending(ctx)
	if err != nil || !pending {
		return err
	}
	if existing {
		dst := fmt.Sprintf("%s.pre-migration-%s", d.Path, time.Now().UTC().Format("20060102T150405Z"))
		if err := d.Backup(ctx, dst); err != nil {
			return fmt.Errorf("pre-migration backup: %w", err)
		}
		if err := db.Verify(ctx, dst); err != nil {
			return fmt.Errorf("pre-migration backup: %w", err)
		}
		slog.Info("database backed up before migration", "file", dst)
	}
	return d.Migrate(ctx)
}

// initialise creates directories and volume markers. It never enables capture
// or analysis and never overwrites existing evidence.
func initialise(c *core.Core) error {
	for _, dir := range []string{c.Cfg.DataDir, c.Cfg.SpoolDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	for _, sub := range []string{"staging", "ready", "receipts", "scans", "rejected"} {
		if err := os.MkdirAll(filepath.Join(c.Cfg.SpoolDir, sub), 0o770); err != nil {
			return err
		}
	}
	for _, v := range c.Cfg.Volumes {
		if err := c.Files.Check(v.Name); err == nil {
			continue
		}
		// Only mark a directory that is new or empty: a non-empty unmarked
		// directory may be the wrong disk.
		entries, err := os.ReadDir(v.Path)
		if err == nil && len(entries) > 0 {
			return fmt.Errorf("volume %s: %s is not empty and has no marker; run `hearthd volume init %s` if this is intended", v.Name, v.Path, v.Name)
		}
		if err := c.Files.Init(v.Name); err != nil {
			return err
		}
	}
	fmt.Println("initialised")
	return nil
}

func doctor(ctx context.Context, c *core.Core) error {
	bad := 0
	report := func(name string, err error, detail string) {
		if err != nil {
			bad++
			fmt.Printf("FAIL  %-22s %v\n", name, err)
			return
		}
		fmt.Printf("ok    %-22s %s\n", name, detail)
	}
	pending, _, err := c.DB.Pending(ctx)
	if err == nil && pending {
		err = errors.New("migrations pending; run `hearthd init`")
	}
	report("database", err, c.Cfg.Database)
	for _, v := range c.Cfg.Volumes {
		free, _, err := c.Files.Free(v.Name)
		report("volume "+v.Name, err, fmt.Sprintf("%.1f GiB free", float64(free)/(1<<30)))
	}
	fmt.Printf("info  %-22s %s\n", "compute coordinator", c.Compute.Name())
	for _, role := range []struct {
		name, preset string
		images       bool
	}{{"chat", c.Cfg.ModelServer.Chat, false}, {"describe", c.Cfg.ModelServer.Describe, true}} {
		if err := c.Gateway.Ready(ctx, role.preset, role.images); err != nil {
			fmt.Printf("info  %-22s unavailable: %v\n", "model role "+role.name, err)
		} else {
			fmt.Printf("ok    %-22s %s\n", "model role "+role.name, role.preset)
		}
	}
	if c.Embedder == nil {
		fmt.Println("info  embeddings             not configured; search is lexical")
	} else if _, model, err := c.Embedder.Embed(ctx, []string{"health"}); err != nil {
		fmt.Printf("info  %-22s unavailable: %v\n", "embeddings", err)
	} else {
		report("embeddings", nil, model)
	}
	if bad > 0 {
		return fmt.Errorf("%d check(s) failed", bad)
	}
	return nil
}

func importFiles(ctx context.Context, c *core.Core, camera string, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	start := fs.String("start", "", "recording start (RFC3339); omit if unknown")
	var names []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		args = fs.Args()
		if len(args) > 0 {
			names, args = append(names, args[0]), args[1:]
		}
	}
	var at *time.Time
	if *start != "" {
		if len(names) > 1 {
			return errors.New("-start describes one recording; import the files one at a time")
		}
		t, err := time.Parse(time.RFC3339, *start)
		if err != nil {
			return err
		}
		at = &t
	}
	for _, n := range names {
		if _, err := c.ImportFile(n, camera, at); err != nil {
			return err
		}
	}
	receipts, err := c.IngestSpool(ctx)
	for _, r := range receipts {
		reason := ""
		if r.Reason != nil {
			reason = ": " + *r.Reason
		}
		fmt.Println(r.BundleID, r.Status+reason)
	}
	return err
}

// restore installs a verified snapshot and keeps the replaced database aside.
// Deletions made after the snapshot are replayed from the ledger on start.
func restore(ctx context.Context, cfg *config.Config, src string) error {
	if err := db.Verify(ctx, src); err != nil {
		return err
	}
	if _, err := os.Stat(cfg.Database); err == nil {
		aside := fmt.Sprintf("%s.replaced-%s", cfg.Database, time.Now().UTC().Format("20060102T150405Z"))
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(cfg.Database+suffix, aside+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		fmt.Println("previous database kept at", aside)
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(filepath.Dir(cfg.Database), 0o700); err != nil {
		return err
	}
	dst, err := os.OpenFile(cfg.Database, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer dst.Close()
	if _, err := dst.ReadFrom(f); err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	return evidence.SyncDir(filepath.Dir(cfg.Database))
}

// pause holds descriptions, or with "gpu" all accelerator work.
func pause(ctx context.Context, c *core.Core, args []string) error {
	gpu := len(args) > 0 && args[0] == "gpu"
	if gpu {
		args = args[1:]
	}
	d := 24 * time.Hour
	if len(args) == 1 {
		var err error
		if d, err = time.ParseDuration(args[0]); err != nil {
			return fmt.Errorf("how long, such as 3h or 90m: %w", err)
		}
	} else if len(args) > 1 {
		return errUsage
	}
	until, err := c.Hold(ctx, d, gpu)
	if err != nil {
		return err
	}
	what := "descriptions and daily stories are"
	if gpu {
		what = "all GPU work is"
	}
	fmt.Printf("%s paused until %s; recordings are still collected.\n"+
		"Work already running finishes first. Run `hearthd resume` to continue sooner.\n", what, until.In(c.Loc).Format("Mon 2 Jan 2006 15:04"))
	if gpu {
		if err := c.Gateway.Unload(ctx, c.Cfg.ModelServer.Describe, 3*time.Minute); err != nil {
			fmt.Println("the model server may still hold the description model:", err)
		}
	}
	return nil
}

func serve(ctx context.Context, c *core.Core) error {
	c.Deferred = true
	// Deletions recorded outside the database apply before anything is served.
	if err := c.ReplayRevocations(ctx); err != nil {
		return fmt.Errorf("replaying deletions: %w", err)
	}
	if err := c.Recover(ctx); err != nil {
		return err
	}
	handler := (&api.Server{Core: c, Version: version}).Handler()
	srv := &http.Server{
		Addr:              c.Cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		if c.Cfg.TLSCert != "" {
			err = srv.ListenAndServeTLS(c.Cfg.TLSCert, c.Cfg.TLSKey)
		} else {
			err = srv.ListenAndServe()
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	g.Go(func() error {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			return srv.Close()
		}
		return nil
	})
	if l := c.Cfg.LAN; l.Listen != "" {
		lan := &http.Server{Addr: l.Listen, Handler: api.HomeNetwork(handler),
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		g.Go(func() error {
			if err := lan.ListenAndServeTLS(l.TLSCert, l.TLSKey); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		})
		g.Go(func() error {
			<-ctx.Done()
			return lan.Close()
		})
	}
	every := func(d time.Duration, name string, fn func(context.Context) error) {
		g.Go(func() error {
			t := time.NewTicker(d)
			defer t.Stop()
			for {
				// A failing task is logged and retried; it never stops the rest.
				if err := fn(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("background task failed", "task", name, "error", err)
				}
				select {
				case <-ctx.Done():
					return nil
				case <-t.C:
				}
			}
		})
	}
	every(5*time.Second, "ingest", func(ctx context.Context) error {
		_, err := c.IngestSpool(ctx)
		return errors.Join(err, c.IngestScans(ctx))
	})
	every(30*time.Second, "housekeeping", c.Housekeeping)
	every(10*time.Second, "recheck", func(ctx context.Context) error {
		_, err := c.RecheckPending(ctx)
		return err
	})
	every(10*time.Second, "embeddings", func(ctx context.Context) error {
		for {
			n, err := c.EmbedPending(ctx)
			if err != nil || n == 0 {
				return err
			}
		}
	})
	for range min(max(c.Cfg.ModelServer.DescribeParallel, 1), 4) {
		every(20*time.Second, "describe", func(ctx context.Context) error {
			for {
				did, err := c.DescribeOne(ctx)
				if err != nil || !did || ctx.Err() != nil {
					return err
				}
			}
		})
	}
	every(20*time.Second, "story", func(ctx context.Context) error {
		_, err := c.StoryOne(ctx)
		return err
	})
	every(10*time.Minute, "cognition", c.Cognize)
	every(time.Minute, "export", c.SyncExport)
	every(time.Minute, "backup", c.ScheduledBackup)
	every(time.Hour, "retention", c.ApplyRetention)
	every(time.Minute, "notify", c.Notify)
	every(10*time.Second, "receipts", c.ReadReceipts)
	slog.Info("hearthd listening", "address", c.Cfg.Listen, "version", version)
	return g.Wait()
}
