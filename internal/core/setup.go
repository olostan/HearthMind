package core

// What the web setup and system check need beyond the household data itself.

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"filippo.io/age"

	"github.com/olostan/HearthMind/internal/config"
)

// BackupConfig is the file's backup section, or what an administrator chose in
// the web app when the file has none.
func (c *Core) BackupConfig(ctx context.Context) (config.Backup, error) {
	b := c.Cfg.Backup
	if b.Dir != "" {
		return b, nil
	}
	dir, err := c.setting(ctx, c.DB.Read, "backup.dir", "")
	if err != nil || dir == "" {
		return b, err
	}
	key, err := c.setting(ctx, c.DB.Read, "backup.recipient", "")
	b.Dir, b.Recipients, b.IncludeEvidence = dir, []string{key}, true
	return b, err
}

// SetUpBackup turns on encrypted daily backups into dir and returns the secret
// key. The key is not stored: without the administrator's copy no archive opens.
func (c *Core) SetUpBackup(ctx context.Context, actor, dir string) (string, error) {
	if c.Cfg.Backup.Dir != "" {
		return "", invalid("backup is set in the configuration file; change it there")
	}
	dir = filepath.Clean(strings.TrimSpace(dir))
	data := filepath.Clean(c.Cfg.DataDir)
	if !filepath.IsAbs(dir) || dir == "/" || dir == data || strings.HasPrefix(dir, data+string(filepath.Separator)) {
		return "", invalid("give a full folder path outside the data folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", invalid("cannot create that folder")
	}
	probe, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return "", invalid("cannot write to that folder")
	}
	probe.Close()
	os.Remove(probe.Name())
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", err
	}
	err = c.tx(ctx, func(t *sql.Tx) error {
		for k, v := range map[string]string{"backup.dir": dir, "backup.recipient": id.Recipient().String(), "backup.last_attempt": "0"} {
			if err := setSetting(ctx, t, k, v); err != nil {
				return err
			}
		}
		return c.audit(ctx, t, actor, "backup.configure", map[string]any{})
	})
	return id.String(), err
}

// Overview is the state the system check judges. It holds counts and times only.
type Overview struct {
	WorkerSeenMS  int64
	Failed        int
	Blocked       map[string]int
	Pending       int
	OldestPending int64 // seconds
	Clips         int
	Analysed      int
	People        int
	Recognised    int // clips with a named person or pet
	BackupDir     string
	BackupStatus  string
	BackupOKMS    int64
}

func (c *Core) Overview(ctx context.Context) (Overview, error) {
	o := Overview{Blocked: map[string]int{}}
	var oldest sql.NullInt64
	err := c.DB.Read.QueryRowContext(ctx, `SELECT
		(SELECT COALESCE(max(last_seen_at),0) FROM workers WHERE revoked=0),
		(SELECT count(*) FROM jobs WHERE state='PERMANENT_FAILURE'),
		(SELECT count(*) FROM jobs WHERE state IN ('PENDING','RETRY_WAIT','LEASED')),
		(SELECT min(created_at) FROM jobs WHERE state IN ('PENDING','RETRY_WAIT')),
		(SELECT count(*) FROM media_assets WHERE state='available'),
		(SELECT count(*) FROM media_assets a WHERE a.state='available' AND EXISTS(SELECT 1 FROM processor_runs r WHERE r.asset_id=a.id AND r.processor='perceive' AND r.status='current')),
		(SELECT count(*) FROM entities WHERE status='active'),
		(SELECT count(DISTINCT t.asset_id) FROM identity_hypotheses h JOIN tracks t ON t.id=h.track_id WHERE h.status='current' AND h.entity_id IS NOT NULL)`).
		Scan(&o.WorkerSeenMS, &o.Failed, &o.Pending, &oldest, &o.Clips, &o.Analysed, &o.People, &o.Recognised)
	if err != nil {
		return o, err
	}
	if oldest.Valid {
		o.OldestPending = max(0, (c.now()-oldest.Int64)/1000)
	}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var reason string
		var n int
		err := r.Scan(&reason, &n)
		o.Blocked[reason] = n
		return err
	}, "SELECT blocked_reason,count(*) FROM jobs WHERE state='PENDING' AND blocked_reason IS NOT NULL AND blocked_reason<>'' GROUP BY 1"); err != nil {
		return o, err
	}
	b, err := c.BackupConfig(ctx)
	if err != nil {
		return o, err
	}
	o.BackupDir = b.Dir
	if o.BackupStatus, err = c.setting(ctx, c.DB.Read, "backup.last_status", ""); err != nil {
		return o, err
	}
	raw, err := c.setting(ctx, c.DB.Read, "backup.last_ok", "0")
	if err != nil {
		return o, err
	}
	o.BackupOKMS, err = strconv.ParseInt(raw, 10, 64)
	return o, err
}

// RetryFailed queues every permanently failed job again.
func (c *Core) RetryFailed(ctx context.Context, actor string) (int, error) {
	var ids []string
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		ids = append(ids, id)
		return err
	}, "SELECT id FROM jobs WHERE state='PERMANENT_FAILURE' LIMIT 500"); err != nil {
		return 0, err
	}
	for i, id := range ids {
		if err := c.Retry(ctx, actor, id); err != nil {
			return i, err
		}
	}
	return len(ids), nil
}
