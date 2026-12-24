// Package db opens the authoritative SQLite database (ADR-0003): one writer
// connection that takes the write lock at BEGIN, plus a bounded read pool.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB separates the serialized writer from concurrent readers.
type DB struct {
	Write *sql.DB
	Read  *sql.DB
	Path  string
}

func dsn(path string, extra url.Values) string {
	q := url.Values{}
	q["_pragma"] = []string{
		"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)",
		"foreign_keys(1)", "secure_delete(1)",
	}
	for k, v := range extra {
		q[k] = append(q[k], v...)
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
}

// Open opens (creating if needed) the database file and verifies FTS5.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Create with private permissions before the driver does.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("database file: %w", err)
	}
	f.Close()
	w, err := sql.Open("sqlite", dsn(path, url.Values{"_txlock": {"immediate"}}))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite", dsn(path, url.Values{"_pragma": {"query_only(1)"}}))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(8)
	d := &DB{Write: w, Read: r, Path: path}
	if _, err := w.ExecContext(ctx, "CREATE VIRTUAL TABLE temp.fts_probe USING fts5(x, tokenize='trigram'); DROP TABLE temp.fts_probe"); err != nil {
		d.Close()
		return nil, fmt.Errorf("SQLite build lacks FTS5 trigram: %w", err)
	}
	return d, nil
}

func (d *DB) Close() {
	_ = d.Read.Close()
	_ = d.Write.Close()
}

func (d *DB) provider() (*goose.Provider, error) {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectSQLite3, d.Write, sub)
}

// Pending reports whether migrations are outstanding and whether the database
// already holds a schema (so that the caller can back it up first).
func (d *DB) Pending(ctx context.Context) (pending, existing bool, err error) {
	p, err := d.provider()
	if err != nil {
		return false, false, err
	}
	pending, err = p.HasPending(ctx)
	if err != nil {
		return false, false, err
	}
	v, err := p.GetDBVersion(ctx)
	return pending, v > 0, err
}

// Migrate applies all pending migrations.
func (d *DB) Migrate(ctx context.Context) error {
	p, err := d.provider()
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// Reset rolls every migration back. Only for tests.
func (d *DB) Reset(ctx context.Context) error {
	p, err := d.provider()
	if err != nil {
		return err
	}
	_, err = p.DownTo(ctx, 0)
	return err
}

// Backup writes a consistent snapshot to a new file while the database is in use.
func (d *DB) Backup(ctx context.Context, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("backup target already exists: %s", dst)
	}
	// A separate connection: the read pool refuses writes and the writer must
	// stay free for ingestion while the snapshot runs.
	c, err := sql.Open("sqlite", dsn(d.Path, nil))
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o600)
}

// Verify runs SQLite's integrity and foreign-key checks on a database file.
func Verify(ctx context.Context, path string) error {
	c, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		return err
	}
	defer c.Close()
	var res string
	if err := c.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity check failed: %s", res)
	}
	rows, err := c.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("foreign key check failed")
	}
	return rows.Err()
}
