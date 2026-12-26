package core_test

import (
	"context"
	"testing"
	"time"
)

func TestHoldEndsByItselfOrOnRequest(t *testing.T) {
	ctx := context.Background()
	c, _, _ := faultWorld(t)
	now := time.Now()
	c.Now = func() time.Time { return now }
	held := func() bool {
		until, err := c.HeldUntil(ctx, c.DB.Read)
		ok(t, err)
		return !until.IsZero()
	}
	_, err := c.Hold(ctx, time.Hour)
	ok(t, err)
	if !held() {
		t.Fatal("not held")
	}
	now = now.Add(2 * time.Hour)
	if held() {
		t.Fatal("a hold must end by itself")
	}
	_, err = c.Hold(ctx, time.Hour)
	ok(t, err)
	ok(t, c.Unhold(ctx))
	if held() {
		t.Fatal("still held after resume")
	}
}
