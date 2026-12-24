package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigrateUpDownBackupVerify(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for range 2 {
		if err := d.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if err := d.Reset(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Read.ExecContext(ctx, "INSERT INTO settings VALUES('a','1')"); err == nil {
		t.Fatal("read pool must not write")
	}
	b := filepath.Join(t.TempDir(), "b.db")
	if err := d.Backup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := d.Backup(ctx, b); err == nil {
		t.Fatal("backup must not overwrite")
	}
}
