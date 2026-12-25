package core

import (
	"archive/tar"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/olostan/HearthMind/internal/config"
	"github.com/olostan/HearthMind/internal/db"
	"github.com/olostan/HearthMind/internal/evidence"
)

// Backup archives are age-encrypted tar files holding a verified database
// snapshot, the deletion ledger and the configuration. Originals, when included,
// are stored once each as encrypted blobs named by their hash.
const (
	backupPrefix = "hearthmind-"
	backupSuffix = ".tar.age"
	stampLayout  = "20060102T150405Z"
)

// NewBackupKey writes a new identity file and returns the public recipient.
// Whoever holds that file can read every backup; keep a copy off this machine.
func NewBackupKey(path string) (string, error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintf(f, "# public key: %s\n%s\n", id.Recipient(), id)
	return id.Recipient().String(), errors.Join(err, f.Sync(), f.Close())
}

func recipients(b config.Backup) ([]age.Recipient, error) {
	var out []age.Recipient
	for _, s := range b.Recipients {
		r, err := age.ParseX25519Recipient(s)
		if err != nil {
			return nil, fmt.Errorf("backup.recipients: %w", err)
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, invalid("backup.recipients is empty: backups are always encrypted")
	}
	return out, nil
}

func encryptTo(path string, rec []age.Recipient, fill func(io.Writer) error) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	w, err := age.Encrypt(tmp, rec...)
	if err != nil {
		return err
	}
	if err := fill(w); err != nil {
		return err
	}
	if err := errors.Join(w.Close(), tmp.Sync()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return evidence.SyncDir(filepath.Dir(path))
}

// RunBackup makes one backup now, records the result and prunes old archives.
func (c *Core) RunBackup(ctx context.Context) (string, error) {
	path, err := c.backup(ctx)
	status := "ok"
	if err != nil {
		status = "failed"
	}
	rec := c.tx(context.WithoutCancel(ctx), func(t *sql.Tx) error {
		if err := setSetting(ctx, t, "backup.last_attempt", strconv.FormatInt(c.now(), 10)); err != nil {
			return err
		}
		if err := setSetting(ctx, t, "backup.last_status", status); err != nil {
			return err
		}
		if status != "ok" {
			return nil
		}
		return setSetting(ctx, t, "backup.last_ok", strconv.FormatInt(c.now(), 10))
	})
	return path, errors.Join(err, rec)
}

func (c *Core) backup(ctx context.Context) (string, error) {
	b, err := c.BackupConfig(ctx)
	if err != nil {
		return "", err
	}
	dir := b.Dir
	if dir == "" {
		return "", invalid("backup.dir is not configured")
	}
	rec, err := recipients(b)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The snapshot is plaintext: keep it beside the database, not on the target.
	work, err := os.MkdirTemp(c.Cfg.DataDir, "backup-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	snap := filepath.Join(work, "hearthmind.db")
	if err := c.DB.Backup(ctx, snap); err != nil {
		return "", err
	}
	if err := db.Verify(ctx, snap); err != nil {
		return "", err
	}
	members := map[string]string{"hearthmind.db": snap, "revocations.jsonl": c.ledgerPath()}
	if c.Cfg.Path != "" {
		members["hearthmind.yaml"] = c.Cfg.Path
	}
	if c.Push != nil {
		members["vapid.key"] = filepath.Join(c.Cfg.DataDir, "vapid.key")
	}
	path := filepath.Join(dir, backupPrefix+c.Now().UTC().Format(stampLayout)+backupSuffix)
	err = encryptTo(path, rec, func(w io.Writer) error {
		tw := tar.NewWriter(w)
		names := make([]string, 0, len(members))
		for n := range members {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, name := range names {
			if err := addFile(tw, name, members[name]); err != nil {
				return err
			}
		}
		return tw.Close()
	})
	if err != nil {
		return "", err
	}
	if b.IncludeEvidence {
		if err := c.backupEvidence(ctx, b.Dir, rec); err != nil {
			return path, err
		}
	}
	return path, pruneBackups(b)
}

func addFile(tw *tar.Writer, name, path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: st.ModTime()}); err != nil {
		return err
	}
	// The ledger may grow while it is read; take the size announced above.
	_, err = io.CopyN(tw, f, st.Size())
	return err
}

func (c *Core) backupEvidence(ctx context.Context, target string, rec []age.Recipient) error {
	dir := filepath.Join(target, "evidence")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	keep := map[string]fileRef{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var sha string
		var f fileRef
		err := r.Scan(&sha, &f.volume, &f.key)
		keep[sha+".age"] = f
		return err
	}, `SELECT sha256,volume,rel_key FROM media_assets WHERE state IN ('available','missing')
		UNION SELECT sha256,volume,rel_key FROM receipts WHERE state<>'erasing'`); err != nil {
		return err
	}
	// Evicted and erased originals leave the backup too.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, ok := keep[e.Name()]; !ok {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	var failed []error
	for name, ref := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := c.Files.Open(ref.volume, ref.key)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		err = encryptTo(filepath.Join(dir, name), rec, func(w io.Writer) error { _, err := io.Copy(w, f); return err })
		f.Close()
		if err != nil {
			return err
		}
	}
	return errors.Join(failed...)
}

// archives lists backup files, newest first.
func archives(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, backupPrefix) && strings.HasSuffix(n, backupSuffix) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out, nil
}

// pruneBackups keeps the newest archive of each recent day and week.
func pruneBackups(b config.Backup) error {
	names, err := archives(b.Dir)
	if err != nil {
		return err
	}
	days, weeks := map[string]bool{}, map[string]bool{}
	for _, n := range names {
		at, err := time.Parse(stampLayout, strings.TrimSuffix(strings.TrimPrefix(n, backupPrefix), backupSuffix))
		if err != nil {
			continue
		}
		day := at.Format(time.DateOnly)
		y, w := at.ISOWeek()
		week := fmt.Sprintf("%d-%d", y, w)
		keep := false
		if !days[day] && len(days) < b.KeepDaily {
			days[day], keep = true, true
		}
		if !weeks[week] && len(weeks) < b.KeepWeekly {
			weeks[week], keep = true, true
		}
		if !keep {
			if err := os.Remove(filepath.Join(b.Dir, n)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ScheduledBackup runs the daily backup once its time has passed.
func (c *Core) ScheduledBackup(ctx context.Context) error {
	b, err := c.BackupConfig(ctx)
	if err != nil || b.Dir == "" {
		return err
	}
	now := c.Now().In(c.Loc)
	at := minutesOfDay(b.At)
	due := time.Date(now.Year(), now.Month(), now.Day(), at/60, at%60, 0, 0, c.Loc)
	if now.Before(due) {
		due = due.AddDate(0, 0, -1)
	}
	last, err := c.intSetting(ctx, "backup.last_ok")
	if err != nil || last >= due.UnixMilli() {
		return err
	}
	// Retry a failure hourly, not every tick.
	tried, err := c.intSetting(ctx, "backup.last_attempt")
	if err != nil || c.now()-tried < time.Hour.Milliseconds() {
		return err
	}
	_, err = c.RunBackup(ctx)
	return err
}

func (c *Core) intSetting(ctx context.Context, key string) (int64, error) {
	s, err := c.setting(ctx, c.DB.Read, key, "0")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(s, 10, 64)
}

// Unpack decrypts an archive into an empty directory.
func Unpack(archive, identityFile, dir string) error {
	keys, err := os.Open(identityFile)
	if err != nil {
		return err
	}
	defer keys.Close()
	ids, err := age.ParseIdentities(keys)
	if err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := age.Decrypt(f, ids...)
	if err != nil {
		return fmt.Errorf("decrypting %s: %w", filepath.Base(archive), err)
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		// Only the flat names this program writes are accepted.
		if h.Typeflag != tar.TypeReg || !slices.Contains([]string{"hearthmind.db", "revocations.jsonl", "hearthmind.yaml", "vapid.key"}, h.Name) {
			return fmt.Errorf("unexpected entry %q in backup", h.Name)
		}
		out, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, tr)
		if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
			return err
		}
	}
}

// Drill proves the newest backup can be decrypted and passes integrity checks.
// It restores into a scratch directory and changes nothing live.
func (c *Core) Drill(ctx context.Context, identityFile string) (archive string, assets int, err error) {
	b, err := c.BackupConfig(ctx)
	if err != nil {
		return "", 0, err
	}
	names, err := archives(b.Dir)
	if err != nil {
		return "", 0, err
	}
	if len(names) == 0 {
		return "", 0, errors.New("no backup archives found")
	}
	archive = names[0]
	work, err := os.MkdirTemp(c.Cfg.DataDir, "drill-*")
	if err != nil {
		return archive, 0, err
	}
	defer os.RemoveAll(work)
	if err := Unpack(filepath.Join(b.Dir, archive), identityFile, work); err != nil {
		return archive, 0, err
	}
	snap := filepath.Join(work, "hearthmind.db")
	if err := db.Verify(ctx, snap); err != nil {
		return archive, 0, err
	}
	d, err := db.Open(ctx, snap)
	if err != nil {
		return archive, 0, err
	}
	defer d.Close()
	return archive, assets, d.Read.QueryRowContext(ctx, "SELECT count(*) FROM media_assets WHERE state<>'erased'").Scan(&assets)
}

// MergeLedger adds the deletions recorded in another ledger, so restoring an
// archive never forgets a later deletion.
func (c *Core) MergeLedger(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	have, err := os.ReadFile(c.ledgerPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	lines := strings.SplitAfter(string(have), "\n")
	f, err := os.OpenFile(c.ledgerPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if strings.HasSuffix(l, "\n") && !slices.Contains(lines, l) {
			if _, err := f.WriteString(l); err != nil {
				f.Close()
				return err
			}
		}
	}
	return errors.Join(f.Sync(), f.Close())
}

// RestoreEvidence copies back originals that the database expects but the
// volumes lack, verifying each hash.
func (c *Core) RestoreEvidence(ctx context.Context, identityFile string) (restored int, err error) {
	b, err := c.BackupConfig(ctx)
	if err != nil {
		return 0, err
	}
	keys, err := os.Open(identityFile)
	if err != nil {
		return 0, err
	}
	defer keys.Close()
	ids, err := age.ParseIdentities(keys)
	if err != nil {
		return 0, err
	}
	type row struct{ id, sha, vol, key string }
	var rows []row
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var x row
		err := r.Scan(&x.id, &x.sha, &x.vol, &x.key)
		rows = append(rows, x)
		return err
	}, `SELECT id,sha256,volume,rel_key FROM media_assets WHERE state IN ('available','missing')
		UNION ALL SELECT id,sha256,volume,rel_key FROM receipts WHERE state<>'erasing' ORDER BY id`); err != nil {
		return 0, err
	}
	var failed []error
	for _, x := range rows {
		if p, err := c.Files.Path(x.vol, x.key); err != nil {
			failed = append(failed, err)
			continue
		} else if _, err := os.Stat(p); err == nil {
			continue
		}
		f, err := os.Open(filepath.Join(b.Dir, "evidence", x.sha+".age"))
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: not in the backup", x.id))
			continue
		}
		r, err := age.Decrypt(f, ids...)
		if err == nil {
			_, _, err = c.Files.Put(x.vol, x.key, r, x.sha)
		}
		f.Close()
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", x.id, err))
			continue
		}
		if err := c.tx(ctx, func(t *sql.Tx) error {
			return exec(ctx, t, "UPDATE media_assets SET state='available' WHERE id=? AND state='missing'", x.id)
		}); err != nil {
			return restored, err
		}
		restored++
	}
	return restored, errors.Join(failed...)
}
