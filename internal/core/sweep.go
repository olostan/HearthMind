package core

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// orphanAge leaves room for a result that is being published right now.
const orphanAge = time.Hour

// sweep removes files that no row refers to: what a crash between writing and
// committing, or between committing a deletion and unlinking, leaves behind.
// Such files can hold household imagery. Originals are not swept: an
// interrupted import is replayed onto the same key.
func (c *Core) sweep(ctx context.Context) error {
	if err := c.sweepStaging(ctx); err != nil {
		return err
	}
	// Listed before reading the references, so a file published in between is
	// never seen as unreferenced.
	type found struct{ volume, key string }
	var candidates []found
	for _, v := range c.Cfg.Volumes {
		if c.Files.Check(v.Name) != nil {
			continue
		}
		for _, prefix := range []string{"derived", "receipts"} {
			err := filepath.WalkDir(filepath.Join(v.Path, prefix), func(p string, d fs.DirEntry, err error) error {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				} else if err != nil || d.IsDir() {
					return err
				}
				info, err := d.Info()
				if err != nil || time.Since(info.ModTime()) < orphanAge {
					return nil
				}
				rel, err := filepath.Rel(v.Path, p)
				candidates = append(candidates, found{v.Name, filepath.ToSlash(rel)})
				return err
			})
			if err != nil {
				return err
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	known := map[string]bool{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var v, k string
		err := r.Scan(&v, &k)
		known[path.Join(v, k)] = true
		return err
	}, "SELECT volume,rel_key FROM derived_files UNION ALL SELECT volume,rel_key FROM receipts"); err != nil {
		return err
	}
	for _, f := range candidates {
		if !known[path.Join(f.volume, f.key)] {
			if err := c.Files.Remove(f.volume, f.key); err != nil {
				c.Log.Warn("unreferenced file not removed", "error", err)
			}
		}
	}
	return nil
}

// sweepStaging drops uploads of attempts that can no longer complete.
func (c *Core) sweepStaging(ctx context.Context) error {
	root := filepath.Join(c.Cfg.DataDir, "staging")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, e := range entries {
		i := strings.LastIndex(e.Name(), "-")
		if i < 0 {
			continue
		}
		gen, err := strconv.ParseInt(e.Name()[i+1:], 10, 64)
		if err != nil {
			continue
		}
		var live int
		if err := c.DB.Read.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE id=? AND state='RUNNING' AND lease_generation=?",
			e.Name()[:i], gen).Scan(&live); err != nil {
			return err
		}
		if live == 0 {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeDerived drops everything derived from one recording on every volume,
// including files no row ever referred to.
func (c *Core) removeDerived(assetID string) error {
	for _, v := range c.Cfg.Volumes {
		if err := c.Files.Check(v.Name); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(v.Path, "derived", assetID)); err != nil {
			return err
		}
	}
	return nil
}
