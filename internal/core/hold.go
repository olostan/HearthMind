package core

// A hold keeps descriptions and daily stories waiting, the long model work, to
// leave the accelerators to something else. Unlike the privacy pause it cancels
// nothing: clips are still collected and analysed, held jobs stay queued and
// carry on when the hold ends. It lives in the database, so a running server
// obeys it at once.

import (
	"context"
	"strconv"
	"time"
)

const holdKey = "hold_until"

// Hold stops new descriptions and stories for a while.
func (c *Core) Hold(ctx context.Context, d time.Duration) (time.Time, error) {
	if d <= 0 {
		return time.Time{}, invalid("a pause needs a positive duration")
	}
	until := c.Now().Add(d)
	return until, c.setHold(ctx, until.UnixMilli(), "compute.hold")
}

// Unhold ends a hold early.
func (c *Core) Unhold(ctx context.Context) error { return c.setHold(ctx, 0, "compute.resume") }

func (c *Core) setHold(ctx context.Context, until int64, action string) error {
	t, err := c.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if err := setSetting(ctx, t, holdKey, strconv.FormatInt(until, 10)); err != nil {
		return err
	}
	if err := c.audit(ctx, t, "operator", action, map[string]any{"until": until}); err != nil {
		return err
	}
	return t.Commit()
}

// HeldUntil is when the current hold ends; zero when there is none.
func (c *Core) HeldUntil(ctx context.Context, x q) (time.Time, error) {
	v, err := c.setting(ctx, x, holdKey, "0")
	if err != nil {
		return time.Time{}, err
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ms <= c.Now().UnixMilli() {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}
