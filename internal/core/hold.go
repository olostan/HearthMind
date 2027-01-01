package core

// A hold keeps model work waiting, to leave the accelerators to something else.
// There are two: descriptions and daily stories only, the long model work; or
// everything that runs on a GPU. Unlike the privacy pause neither cancels
// anything: clips are still collected, held jobs stay queued and carry on when
// the hold ends. Holds live in the database, so a running server obeys at once.

import (
	"context"
	"strconv"
	"time"
)

const (
	holdKey    = "hold_until"     // descriptions and stories
	gpuHoldKey = "gpu_hold_until" // all accelerator work

	// Descriptions need every card, so they wait while this much detection,
	// recognition and transcription is queued.
	describeYields = 150
)

// Hold stops new descriptions and stories for a while; with gpu, also
// detection, recognition and transcripts. Only the file check goes on.
func (c *Core) Hold(ctx context.Context, d time.Duration, gpu bool) (time.Time, error) {
	if d <= 0 {
		return time.Time{}, invalid("a pause needs a positive duration")
	}
	until := c.Now().Add(d)
	key, action := holdKey, "compute.hold"
	if gpu {
		key, action = gpuHoldKey, "compute.hold_gpu"
	}
	return until, c.setHold(ctx, until.UnixMilli(), action, key)
}

// Unhold ends both holds early.
func (c *Core) Unhold(ctx context.Context) error {
	return c.setHold(ctx, 0, "compute.resume", holdKey, gpuHoldKey)
}

func (c *Core) setHold(ctx context.Context, until int64, action string, keys ...string) error {
	t, err := c.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	for _, key := range keys {
		if err := setSetting(ctx, t, key, strconv.FormatInt(until, 10)); err != nil {
			return err
		}
	}
	if err := c.audit(ctx, t, "operator", action, map[string]any{"until": until}); err != nil {
		return err
	}
	return t.Commit()
}

// HeldUntil is until when descriptions and stories wait; zero when they do not.
func (c *Core) HeldUntil(ctx context.Context, x q) (time.Time, error) {
	gpu, err := c.GPUHeldUntil(ctx, x)
	if err != nil {
		return gpu, err
	}
	only, err := c.until(ctx, x, holdKey)
	if gpu.After(only) {
		return gpu, err
	}
	return only, err
}

// GPUHeldUntil is until when all accelerator work waits; zero when it does not.
func (c *Core) GPUHeldUntil(ctx context.Context, x q) (time.Time, error) {
	return c.until(ctx, x, gpuHoldKey)
}

func (c *Core) until(ctx context.Context, x q, key string) (time.Time, error) {
	v, err := c.setting(ctx, x, key, "0")
	if err != nil {
		return time.Time{}, err
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ms <= c.Now().UnixMilli() {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}
