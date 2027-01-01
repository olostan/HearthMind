// Package compute coordinates shared GPU/model-server use (ADR-0009). A grant
// is a stream-bound lease; losing the stream cancels the grant's context. A
// status report is never treated as a grant.
package compute

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrBusy means the resource was not granted in time. It is a delay, not a failure.
var ErrBusy = errors.New("compute resource busy")

// ErrUnavailable means the coordinator cannot be used; fail closed.
var ErrUnavailable = errors.New("compute coordinator unavailable")

type Request struct {
	Resource string
	Use      string
	Priority string // low | normal | high
	Wait     time.Duration
	TTL      time.Duration
}

// Grant is held until Release. Context is cancelled when the lease is lost.
type Grant struct {
	Context context.Context
	Env     map[string]string
	release func()
}

func (g *Grant) Release() {
	if g != nil && g.release != nil {
		g.release()
	}
}

type Coordinator interface {
	Name() string
	Acquire(ctx context.Context, r Request) (*Grant, error)
}

// None is dedicated mode: always grants, one holder per resource.
type None struct {
	mu    sync.Mutex
	slots map[string]chan struct{}
}

func (*None) Name() string { return "none" }

func (n *None) Acquire(ctx context.Context, r Request) (*Grant, error) {
	n.mu.Lock()
	if n.slots == nil {
		n.slots = map[string]chan struct{}{}
	}
	slot := n.slots[r.Resource]
	if slot == nil {
		slot = make(chan struct{}, 1)
		n.slots[r.Resource] = slot
	}
	n.mu.Unlock()
	t := time.NewTimer(max(r.Wait, time.Millisecond))
	defer t.Stop()
	select {
	case slot <- struct{}{}:
	case <-t.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	gctx, cancel := context.WithCancel(ctx)
	var once sync.Once
	return &Grant{Context: gctx, release: func() { once.Do(func() { cancel(); <-slot }) }}, nil
}

// Leased talks to a resource-leased daemon over its loopback HTTP API.
type Leased struct {
	URL    string
	Owner  string
	Client *http.Client
}

func (*Leased) Name() string { return "resource-leased" }

type leaseLine struct {
	Acquired bool              `json:"acquired"`
	Queued   bool              `json:"queued"`
	Released bool              `json:"released"`
	Error    string            `json:"error"`
	Env      map[string]string `json:"env"`
}

func (l *Leased) Acquire(ctx context.Context, r Request) (*Grant, error) {
	body := map[string]any{
		"resource": r.Resource, "owner": l.Owner, "hold_connection": true, "progress": true,
		"priority": r.Priority,
	}
	if r.Use != "" {
		body["use"] = r.Use
	}
	if r.Wait > 0 {
		body["wait"] = r.Wait.String()
	}
	if r.TTL > 0 {
		body["ttl"] = r.TTL.String()
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// The stream context outlives this call; cancelling it releases the lease.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	fail := func(err error) (*Grant, error) {
		stop()
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	req, err := http.NewRequestWithContext(sctx, http.MethodPost, strings.TrimRight(l.URL, "/")+"/v1/acquire", bytes.NewReader(b))
	if err != nil {
		return fail(err)
	}
	client := l.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrUnavailable, err))
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var line leaseLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			resp.Body.Close()
			return fail(fmt.Errorf("%w: bad reply", ErrUnavailable))
		}
		switch {
		case line.Queued:
			continue
		case line.Error == "busy":
			resp.Body.Close()
			return fail(ErrBusy)
		case line.Error != "" || !line.Acquired:
			resp.Body.Close()
			// Error text only; busy replies can carry other owners' tokens.
			return fail(fmt.Errorf("%w: %s", ErrUnavailable, line.Error))
		}
		gctx, gcancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { // any further line, EOF or error means the lease is gone
			defer close(done)
			sc.Scan()
			gcancel()
		}()
		var once sync.Once
		return &Grant{Context: gctx, Env: line.Env, release: func() {
			once.Do(func() { stop(); cancel(); <-done; resp.Body.Close(); gcancel() })
		}}, nil
	}
	resp.Body.Close()
	// Timed-out waiters may see the stream end without a final line.
	return fail(fmt.Errorf("%w: stream ended before grant", ErrBusy))
}
