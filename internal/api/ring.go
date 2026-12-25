package api

// The web setup for the Ring source. The adapter owns the Ring token; this
// forwards an administrator's choices to its loopback control interface.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/olostan/HearthMind/internal/core"
)

var ringRef = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var errRingUnavailable = fmt.Errorf("%w: the Ring service is not running or not set up", core.ErrConflict)

// ringCall sends one request to the adapter and returns its status code.
func (s *Server) ringCall(ctx context.Context, method, path string, in, out any) (int, error) {
	cfg := s.Core.Cfg.RingControl
	token, err := os.ReadFile(cfg.TokenFile)
	if cfg.URL == "" || err != nil {
		return 0, errRingUnavailable
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(cfg.URL, "/")+path, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	// Never through a proxy: the body can hold the Ring password.
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return 0, errRingUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK && out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return res.StatusCode, errRingUnavailable
		}
	}
	return res.StatusCode, nil
}

// ringDo is ringCall for requests where anything but success is a failure.
func (s *Server) ringDo(ctx context.Context, method, path string, in, out any) error {
	status, err := s.ringCall(ctx, method, path, in, out)
	if err == nil && status != http.StatusOK {
		err = errRingUnavailable
	}
	return err
}

type ringStatus struct {
	Configured    bool           `json:"configured"`
	Authenticated bool           `json:"authenticated"`
	Status        string         `json:"status"`
	Syncing       bool           `json:"syncing"`
	Auto          bool           `json:"auto"`
	Disabled      bool           `json:"disabled"`
	Blocked       string         `json:"blocked"`
	LastCycleAt   string         `json:"last_cycle_at"`
	Allowed       []string       `json:"allowed"`
	Events        map[string]int `json:"events"`
	Days          int            `json:"days"`
	Batch         int            `json:"batch"`
	Waiting       int            `json:"waiting"`
	Older         int            `json:"older"`
}

type ringCamera struct {
	Ref             string `json:"ref"`
	Name            string `json:"name"`
	HasSubscription bool   `json:"has_subscription"`
	Selected        bool   `json:"selected"`
	Identity        bool   `json:"identity"`
}

func (s *Server) ringRoutes(admin func(string, handler)) {
	c := s.Core
	admin("GET /api/v1/ring", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		var st ringStatus
		if err := s.ringDo(r.Context(), "GET", "/status", nil, &st); err != nil {
			return ringStatus{Allowed: []string{}, Events: map[string]int{}}, nil
		}
		st.Configured = true
		return st, nil
	})

	admin("POST /api/v1/ring/login", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		// Ring locks accounts after repeated failures.
		key := "ring|" + ses.user.ID
		if s.throttled(key, false) {
			return nil, fmt.Errorf("%w: too many attempts; wait a few minutes", core.ErrConflict)
		}
		var out struct {
			Result string `json:"result"`
		}
		if err := s.ringDo(r.Context(), "POST", "/login", in, &out); err != nil {
			return nil, err
		}
		if out.Result != "ok" {
			s.throttled(key, true)
		}
		return out, nil
	})

	cameras := func(ctx context.Context) ([]ringCamera, error) {
		var found struct {
			Cameras []ringCamera `json:"cameras"`
		}
		status, err := s.ringCall(ctx, "GET", "/cameras", nil, &found)
		if err != nil {
			return nil, err
		}
		if status == http.StatusConflict {
			return nil, fmt.Errorf("%w: sign in to Ring first", core.ErrConflict)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("%w: Ring did not answer; try again later", core.ErrConflict)
		}
		var st ringStatus
		if err := s.ringDo(ctx, "GET", "/status", nil, &st); err != nil {
			return nil, err
		}
		known, err := c.Cameras(ctx)
		if err != nil {
			return nil, err
		}
		for i := range found.Cameras {
			cam := &found.Cameras[i]
			for _, ref := range st.Allowed {
				cam.Selected = cam.Selected || ref == cam.Ref
			}
			for _, k := range known {
				if k.SourceProvider == "ring" && k.SourceRef == cam.Ref {
					cam.Identity = k.Policy.Identity
				}
			}
		}
		return found.Cameras, nil
	}
	admin("GET /api/v1/ring/cameras", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(cameras(r.Context()))
	})

	// Selecting a camera registers it, permits archiving and analysis (and
	// recognition when asked), and allows the adapter to download it.
	admin("PUT /api/v1/ring/cameras", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Cameras []ringCamera `json:"cameras"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		known, err := c.Cameras(r.Context())
		if err != nil {
			return nil, err
		}
		allowed := []string{}
		for _, cam := range in.Cameras {
			if !cam.Selected {
				continue
			}
			if !ringRef.MatchString(cam.Ref) {
				return nil, fmt.Errorf("%w: bad camera id", core.ErrInvalid)
			}
			id := ""
			for _, k := range known {
				if k.SourceProvider == "ring" && k.SourceRef == cam.Ref {
					id = k.ID
				}
			}
			if id == "" {
				slug := "ring-" + strings.ToLower(strings.ReplaceAll(cam.Ref, "_", "-"))
				created, err := c.CreateCamera(r.Context(), ses.user.ID, core.Camera{Slug: slug[:min(len(slug), 31)],
					Name: cam.Name, SourceProvider: "ring", SourceRef: cam.Ref})
				if err != nil {
					return nil, err
				}
				id = created.ID
			}
			if _, err := c.UpdateCamera(r.Context(), ses.user.ID, id, core.CameraPatch{
				Policy: map[string]bool{"capture": true, "analysis": true, "identity": cam.Identity}}); err != nil {
				return nil, err
			}
			allowed = append(allowed, cam.Ref)
		}
		if err := s.ringDo(r.Context(), "PUT", "/cameras", map[string]any{"cameras": allowed}, nil); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	})

	admin("POST /api/v1/ring/download", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return map[string]any{}, s.ringDo(r.Context(), "POST", "/sync", nil, nil)
	})
	admin("PUT /api/v1/ring/days", func(w http.ResponseWriter, r *http.Request, _ session) (any, error) {
		var in struct {
			Days int `json:"days"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		if in.Days < 0 || in.Days > 3650 {
			return nil, fmt.Errorf("%w: days must be between 0 and 3650", core.ErrInvalid)
		}
		return map[string]any{}, s.ringDo(r.Context(), "PUT", "/days", in, nil)
	})
	admin("PUT /api/v1/ring/auto", func(w http.ResponseWriter, r *http.Request, _ session) (any, error) {
		var in struct {
			Auto bool `json:"auto"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return map[string]any{}, s.ringDo(r.Context(), "PUT", "/auto", in, nil)
	})
}
