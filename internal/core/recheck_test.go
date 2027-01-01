package core_test

import (
	"context"
	"testing"
)

func TestQueuedRecheckIsWorkedThroughOnce(t *testing.T) {
	ctx := context.Background()
	c, _, _ := faultWorld(t)
	did, err := c.RecheckPending(ctx)
	ok(t, err)
	if did {
		t.Fatal("nothing was asked for")
	}
	_, err = c.DB.Write.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('recheck.pending','0 100 true')")
	ok(t, err)
	did, err = c.RecheckPending(ctx)
	ok(t, err)
	again, err := c.RecheckPending(ctx)
	ok(t, err)
	if !did || again {
		t.Fatal("expected exactly one pass", did, again)
	}
}
