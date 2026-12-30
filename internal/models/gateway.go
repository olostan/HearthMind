// Package models is the only path from hearthd to a model server. It enforces
// trust enrolment, takes a compute lease around every call and keeps provider
// formats out of the domain (I-12, I-14, ADR-0007, ADR-0009).
package models

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/olostan/HearthMind/internal/compute"
)

// ErrUnavailable means the role cannot be served now; callers degrade.
var ErrUnavailable = errors.New("model role unavailable")

// Image is one ordered frame with its time in the source clip.
type Image struct {
	TimeMS int64
	JPEG   []byte
}

// Call is one bounded structured-output request.
type Call struct {
	Preset   string
	System   string
	User     string
	Images   []Image
	Schema   map[string]any // JSON Schema of the required reply
	Priority string         // high when a person is waiting, else low
	Wait     time.Duration
	Timeout  time.Duration
}

type Gateway struct {
	URL      string
	APIKey   string
	Trusted  bool
	Resource string // coordinator resource for the server
	Compute  compute.Coordinator
	Client   *http.Client
	// Share is how long calls that overlap may join one lease. After that no
	// more join, so the lease ends and others waiting for the GPU get a turn.
	// Zero gives every call its own lease.
	Share time.Duration

	mu     sync.Mutex
	shared *sharedLease

	// unsafe is set when a lease was lost while the server may still be
	// running our request. Only an operator restart clears it.
	unsafe atomic.Bool
}

type sharedLease struct {
	grant  *compute.Grant
	end    context.CancelFunc // ends the context the lease was asked for with
	since  time.Time
	users  int
	done   chan struct{} // closed when the lease has been released
	closed bool
}

// lease gets the lease for one call and the function that gives it back.
func (g *Gateway) lease(ctx context.Context, r compute.Request) (context.Context, func(), error) {
	if g.Share <= 0 {
		grant, err := g.Compute.Acquire(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		return grant.Context, grant.Release, nil
	}
	for {
		g.mu.Lock()
		s := g.shared
		if s == nil {
			s = &sharedLease{done: make(chan struct{}), since: time.Now()}
			g.shared = s
			g.mu.Unlock()
			// The lease outlives the caller that asked for it, so only the
			// wait for it follows the caller's context.
			own, cancel := context.WithCancel(context.WithoutCancel(ctx))
			stop := context.AfterFunc(ctx, cancel)
			r.TTL += g.Share
			grant, err := g.Compute.Acquire(own, r)
			stop()
			g.mu.Lock()
			defer g.mu.Unlock()
			if err != nil {
				cancel()
				g.shared = nil
				close(s.done)
				return nil, nil, err
			}
			s.grant, s.end, s.since, s.users = grant, cancel, time.Now(), 1
			return grant.Context, func() { g.leave(s) }, nil
		}
		if s.grant != nil && !s.closed && s.grant.Context.Err() == nil && time.Since(s.since) < g.Share {
			s.users++
			g.mu.Unlock()
			return s.grant.Context, func() { g.leave(s) }, nil
		}
		pending := s.grant == nil
		g.mu.Unlock()
		// Wait for the lease being asked for, or for the old one to drain.
		var again <-chan time.Time
		if pending {
			again = time.After(100 * time.Millisecond)
		}
		select {
		case <-s.done:
		case <-again:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (g *Gateway) leave(s *sharedLease) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.users--; s.users > 0 {
		return
	}
	s.closed = true
	s.grant.Release()
	s.end()
	g.shared = nil
	close(s.done)
}

// Ready checks trust, safety and that the preset exists with the input it needs.
// It does not load a model and takes no lease.
func (g *Gateway) Ready(ctx context.Context, preset string, needImages bool) error {
	switch {
	case g == nil || g.URL == "" || preset == "":
		return fmt.Errorf("%w: not configured", ErrUnavailable)
	case !g.Trusted:
		return fmt.Errorf("%w: model server is not enrolled as trusted", ErrUnavailable)
	case g.unsafe.Load():
		return fmt.Errorf("%w: unsafe after lost lease; operator must verify the server and restart", ErrUnavailable)
	}
	var list struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture struct {
				Input []string `json:"input_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := g.do(ctx, http.MethodGet, "/v1/models", nil, &list); err != nil {
		return err
	}
	for _, m := range list.Data {
		if m.ID != preset {
			continue
		}
		if needImages && !slices.Contains(m.Architecture.Input, "image") {
			return fmt.Errorf("%w: preset %q does not accept images", ErrUnavailable, preset)
		}
		return nil
	}
	return fmt.Errorf("%w: preset %q is not offered by the server", ErrUnavailable, preset)
}

// Unload frees the memory a preset holds on the model server. It takes the lease
// first, so that nobody's running request is cut off.
func (g *Gateway) Unload(ctx context.Context, preset string, wait time.Duration) error {
	if g == nil || g.URL == "" || preset == "" {
		return nil
	}
	grant, err := g.Compute.Acquire(ctx, compute.Request{Resource: g.Resource, Use: "unload", Priority: "low", Wait: wait, TTL: time.Minute})
	if err != nil {
		return err
	}
	defer grant.Release()
	var out struct{}
	return g.do(grant.Context, http.MethodPost, "/models/unload", map[string]any{"model": preset}, &out)
}

// JSON runs a call and decodes the reply into out, which must be validated by
// the caller. It returns the model identity the server reported.
func (g *Gateway) JSON(ctx context.Context, c Call, out any) (string, error) {
	if err := g.Ready(ctx, c.Preset, len(c.Images) > 0); err != nil {
		return "", err
	}
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Minute
	}
	held, release, err := g.lease(ctx, compute.Request{
		Resource: g.Resource, Use: c.Preset, Priority: c.Priority, Wait: c.Wait, TTL: c.Timeout,
	})
	if err != nil {
		return "", err
	}
	defer release()
	// The request follows both the lease and the caller.
	rctx, cancel := context.WithTimeout(held, c.Timeout)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()

	var user any = c.User
	if len(c.Images) > 0 {
		parts := []map[string]any{{"type": "text", "text": c.User}}
		for _, im := range c.Images {
			parts = append(parts,
				map[string]any{"type": "text", "text": fmt.Sprintf("frame at %d ms:", im.TimeMS)},
				map[string]any{"type": "image_url", "image_url": map[string]any{
					"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(im.JPEG)}})
		}
		user = parts
	}
	body := map[string]any{
		"model": c.Preset, "temperature": 0, "max_tokens": 1500, "cache_prompt": false,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
		"messages": []map[string]any{
			{"role": "system", "content": c.System},
			{"role": "user", "content": user},
		},
		"response_format": map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "reply", "strict": true, "schema": c.Schema}},
	}
	var reply struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := g.do(rctx, http.MethodPost, "/v1/chat/completions", body, &reply); err != nil {
		// Lease lost mid-request: a client disconnect does not prove that the
		// server stopped, so refuse further GPU dispatch.
		if held.Err() != nil && ctx.Err() == nil {
			g.unsafe.Store(true)
		}
		return "", err
	}
	if len(reply.Choices) == 0 {
		return "", errors.New("model returned no choices")
	}
	d := json.NewDecoder(strings.NewReader(reply.Choices[0].Message.Content))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return "", fmt.Errorf("model output does not match schema: %w", err)
	}
	return reply.Model, nil
}

func (g *Gateway) do(ctx context.Context, method, path string, in, out any) error {
	return doJSON(ctx, g.Client, method, strings.TrimRight(g.URL, "/")+path, g.APIKey, in, out)
}

func doJSON(ctx context.Context, client *http.Client, method, url, key string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if client == nil {
		// Never follow a redirect off the enrolled loopback endpoint.
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// The body may echo the prompt; never put it in an error or log.
		return fmt.Errorf("%w: server answered %d", ErrUnavailable, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

// Embedder calls a loopback OpenAI-compatible embedding service.
type Embedder struct {
	URL    string
	Model  string
	Client *http.Client
}

// Embed returns one vector per input and the exact model identity used.
func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, string, error) {
	if e == nil || e.URL == "" {
		return nil, "", fmt.Errorf("%w: embeddings not configured", ErrUnavailable)
	}
	var reply struct {
		Model string `json:"model"`
		Data  []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	err := doJSON(ctx, e.Client, http.MethodPost, strings.TrimRight(e.URL, "/")+"/v1/embeddings", "",
		map[string]any{"input": texts, "model": e.Model}, &reply)
	if err != nil {
		return nil, "", err
	}
	out := make([][]float32, len(texts))
	for _, d := range reply.Data {
		if d.Index < 0 || d.Index >= len(out) || len(d.Embedding) == 0 {
			return nil, "", errors.New("bad embedding reply")
		}
		out[d.Index] = d.Embedding
	}
	for _, v := range out {
		if v == nil {
			return nil, "", errors.New("embedding missing")
		}
	}
	model := reply.Model
	if model == "" {
		model = e.Model
	}
	return out, model, nil
}

// OCRLine is one recognised line; Box is normalised [x,y,w,h].
type OCRLine struct {
	Text       string    `json:"text"`
	Confidence float64   `json:"confidence"`
	Box        []float64 `json:"box"`
}

// OCR calls the loopback inference service (schemas/CONTRACT.md).
type OCR struct {
	URL    string
	Client *http.Client
}

// Read returns the lines of one image and the exact model identity used.
func (o *OCR) Read(ctx context.Context, contentType string, image []byte) ([]OCRLine, string, error) {
	if o == nil || o.URL == "" {
		return nil, "", fmt.Errorf("%w: OCR not configured", ErrUnavailable)
	}
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.URL, "/")+"/v1/ocr", bytes.NewReader(image))
	if err != nil {
		return nil, "", ErrUnavailable
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: OCR service not reachable", ErrUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("%w: OCR service answered %d", ErrUnavailable, resp.StatusCode)
	} else if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("OCR service rejected the image (%d)", resp.StatusCode)
	}
	var reply struct {
		Model  string    `json:"model"`
		Width  int       `json:"width"`
		Height int       `json:"height"`
		Lines  []OCRLine `json:"lines"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&reply); err != nil || len(reply.Lines) > 2000 {
		return nil, "", errors.New("bad OCR reply")
	}
	return reply.Lines, reply.Model, nil
}

// Cloud is an external chat provider. It is used only for question routing,
// with text the privacy layer has already minimised; it has no access to media,
// records or tools.
type Cloud struct {
	URL, Model, APIKey string
	Client             *http.Client
}

// JSON sends one system and one user message and decodes a strict reply.
func (cl *Cloud) JSON(ctx context.Context, system, user string, schema map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var reply struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	err := doJSON(ctx, cl.Client, http.MethodPost, strings.TrimRight(cl.URL, "/")+"/v1/chat/completions", cl.APIKey, map[string]any{
		"model": cl.Model, "store": false,
		"messages":        []map[string]any{{"role": "system", "content": system}, {"role": "user", "content": user}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "reply", "strict": true, "schema": schema}},
	}, &reply)
	if err != nil {
		return err
	}
	if len(reply.Choices) != 1 {
		return errors.New("cloud reply has no single choice")
	}
	d := json.NewDecoder(strings.NewReader(reply.Choices[0].Message.Content))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return errors.New("cloud reply does not match the schema")
	}
	return nil
}
