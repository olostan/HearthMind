package models

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/compute"
)

type counting struct {
	compute.None
	acquired atomic.Int32
}

func (c *counting) Acquire(ctx context.Context, r compute.Request) (*compute.Grant, error) {
	g, err := c.None.Acquire(ctx, r)
	if err == nil {
		c.acquired.Add(1)
	}
	return g, err
}

func TestOverlappingCallsShareOneLease(t *testing.T) {
	coord := &counting{}
	g := &Gateway{Compute: coord, Share: time.Hour}
	req := compute.Request{Resource: "llm", Wait: time.Second}
	first, releaseFirst, err := g.lease(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, releaseSecond, err := g.lease(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	releaseFirst()
	if first.Err() != nil {
		t.Fatal("the lease ended while a call still used it")
	}
	releaseSecond()
	if first.Err() == nil || coord.acquired.Load() != 1 {
		t.Fatalf("lease not released once: %d acquired", coord.acquired.Load())
	}
}

func TestLateCallWaitsForAFreshLease(t *testing.T) {
	coord := &counting{}
	g := &Gateway{Compute: coord, Share: time.Millisecond}
	req := compute.Request{Resource: "llm", Wait: time.Second}
	_, release, err := g.lease(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := g.lease(ctx, req); err == nil {
		t.Fatal("joined a lease past its sharing time")
	}
	release()
	_, again, err := g.lease(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	again()
	if coord.acquired.Load() != 2 {
		t.Fatalf("%d leases acquired, want 2", coord.acquired.Load())
	}
}

func TestSharedLeaseSurvivesTheFirstCallersCancel(t *testing.T) {
	g := &Gateway{Compute: &compute.None{}, Share: time.Hour}
	req := compute.Request{Resource: "llm", Wait: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	held, releaseFirst, err := g.lease(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	_, releaseSecond, err := g.lease(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	releaseFirst()
	if held.Err() != nil {
		t.Fatal("one caller's cancel ended the other's lease")
	}
	releaseSecond()
}
