// Package api exposes the public and worker HTTP APIs and serves the web app.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/evidence"
)

const cookieName = "hm_session"

type Server struct {
	Core    *core.Core
	Version string

	mu       sync.Mutex
	failures map[string][]time.Time
}

type session struct {
	user  core.User
	token string
}

type handler func(w http.ResponseWriter, r *http.Request, s session) (any, error)

func (s *Server) lang(r *http.Request) string {
	if l := r.URL.Query().Get("language"); l == "uk" || l == "en" {
		return l
	}
	if strings.HasPrefix(r.Header.Get("Accept-Language"), "uk") {
		return "uk"
	}
	return "en"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status, code, msg := http.StatusInternalServerError, "internal", "internal error"
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{core.ErrNotFound, 404, "not_found"}, {core.ErrForbidden, 403, "forbidden"}, {core.ErrConflict, 409, "conflict"},
		{core.ErrStale, 409, "stale"}, {core.ErrInvalid, 422, "invalid"}, {core.ErrAuth, 401, "unauthorized"},
		{evidence.ErrUnavailable, 503, "evidence_unavailable"},
	} {
		if errors.Is(err, m.err) {
			status, code, msg = m.status, m.code, m.err.Error()
			if m.err == core.ErrInvalid || m.err == core.ErrForbidden || m.err == core.ErrConflict {
				msg = err.Error()
			}
			break
		}
	}
	if status == 500 {
		slog.Error("request failed", "error", err)
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func body(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: bad JSON body", core.ErrInvalid)
	}
	return nil
}

var accepted = struct {
	Status int
}{202}

func list(v any, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": v, "next_cursor": nil}, nil
}

// sameOrigin rejects browser requests made by other sites.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (s *Server) auth(admin bool, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie(cookieName)
		if err != nil {
			writeError(w, core.ErrAuth)
			return
		}
		u, csrf, err := s.Core.SessionUser(r.Context(), ck.Value)
		if err != nil {
			writeError(w, err)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead &&
			(r.Header.Get("X-CSRF-Token") != csrf || !sameOrigin(r)) {
			writeError(w, fmt.Errorf("%w: missing or wrong CSRF token", core.ErrForbidden))
			return
		}
		if admin && u.Role != "admin" {
			writeError(w, fmt.Errorf("%w: administrators only", core.ErrForbidden))
			return
		}
		out, err := h(w, r, session{u, ck.Value})
		if err != nil {
			writeError(w, err)
			return
		}
		switch out {
		case nil:
		case accepted:
			writeJSON(w, http.StatusAccepted, map[string]any{})
		default:
			writeJSON(w, http.StatusOK, out)
		}
	}
}

// throttled limits password guessing per client and account.
func (s *Server) throttled(key string, failed bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures == nil {
		s.failures = map[string][]time.Time{}
	}
	cut := time.Now().Add(-5 * time.Minute)
	var keep []time.Time
	for _, t := range s.failures[key] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if failed {
		keep = append(keep, time.Now())
	}
	if len(keep) == 0 {
		delete(s.failures, key)
	} else {
		s.failures[key] = keep
	}
	return len(keep) >= 8
}

func (s *Server) me(u core.User, csrf string) any {
	return map[string]any{"user": u, "csrf": csrf, "timezone": s.Core.Cfg.Timezone}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !sameOrigin(r) {
		writeError(w, core.ErrForbidden)
		return
	}
	if err := body(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	key := host + "|" + strings.ToLower(in.Name)
	if s.throttled(key, false) {
		writeJSON(w, 429, map[string]any{"error": map[string]string{"code": "throttled", "message": "too many attempts; wait a few minutes"}})
		return
	}
	token, csrf, u, err := s.Core.Login(r.Context(), in.Name, in.Password)
	if err != nil {
		if errors.Is(err, core.ErrAuth) {
			s.throttled(key, true)
		}
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: 30 * 86400})
	writeJSON(w, 200, s.me(u, csrf))
}

func parseTime(v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	for _, f := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(f, v); err == nil {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("%w: bad time %q", core.ErrInvalid, v)
}

func window(r *http.Request, c *core.Core, def time.Duration) (from, to int64, err error) {
	q := r.URL.Query()
	f, err := parseTime(q.Get("from"))
	if err != nil {
		return 0, 0, err
	}
	t, err := parseTime(q.Get("to"))
	if err != nil {
		return 0, 0, err
	}
	now := c.Now()
	from, to = now.Add(-def).UnixMilli(), now.Add(24*time.Hour).UnixMilli()
	if f != nil {
		from = f.UnixMilli()
	}
	if t != nil {
		to = t.UnixMilli()
	}
	return from, to, nil
}

// Handler returns the whole HTTP surface.
func (s *Server) Handler() http.Handler {
	c := s.Core
	mux := http.NewServeMux()
	h := func(pattern string, fn handler) { mux.Handle(pattern, s.auth(false, fn)) }
	a := func(pattern string, fn handler) { mux.Handle(pattern, s.auth(true, fn)) }
	id := func(r *http.Request) string { return r.PathValue("id") }
	ctx := func(r *http.Request) context.Context { return r.Context() }

	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	h("POST /api/v1/auth/password", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Current string `json:"current"`
			Next    string `json:"next"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		key := "password|" + ses.user.ID
		if s.throttled(key, false) {
			return nil, fmt.Errorf("%w: too many attempts; wait a few minutes", core.ErrForbidden)
		}
		err := c.ChangePassword(ctx(r), ses.user.ID, ses.token, in.Current, in.Next)
		if errors.Is(err, core.ErrForbidden) {
			s.throttled(key, true)
		}
		return map[string]any{}, err
	})
	h("POST /api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1})
		return map[string]any{}, c.Logout(ctx(r), ses.token)
	})
	h("GET /api/v1/auth/me", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		_, csrf, err := c.SessionUser(ctx(r), ses.token)
		return s.me(ses.user, csrf), err
	})

	h("GET /api/v1/cameras", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Cameras(ctx(r)))
	})
	a("POST /api/v1/cameras", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Slug           string `json:"slug"`
			Name           string `json:"name"`
			Location       string `json:"location"`
			Timezone       string `json:"timezone"`
			SourceProvider string `json:"source_provider"`
			SourceRef      string `json:"source_ref"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return c.CreateCamera(ctx(r), ses.user.ID, core.Camera{Slug: in.Slug, Name: in.Name, Location: in.Location,
			Timezone: in.Timezone, SourceProvider: in.SourceProvider, SourceRef: in.SourceRef})
	})
	a("PATCH /api/v1/cameras/{id}", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in core.CameraPatch
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return c.UpdateCamera(ctx(r), ses.user.ID, id(r), in)
	})
	h("GET /api/v1/topology", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Topology(ctx(r)))
	})
	a("PUT /api/v1/topology", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Items []core.Edge `json:"items"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		if err := c.SetTopology(ctx(r), ses.user.ID, in.Items); err != nil {
			return nil, err
		}
		return list(c.Topology(ctx(r)))
	})

	h("GET /api/v1/day", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.Day(ctx(r), r.URL.Query().Get("date"))
	})
	h("GET /api/v1/timeline", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		q := r.URL.Query()
		from, err := parseTime(q.Get("from"))
		if err != nil {
			return nil, err
		}
		to, err := parseTime(q.Get("to"))
		if err != nil {
			return nil, err
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		return c.Timeline(ctx(r), core.TimelineQuery{From: from, To: to, Camera: q.Get("camera"), Category: q.Get("category"),
			Entity: q.Get("entity"), Cursor: q.Get("cursor"), Limit: limit, Lang: s.lang(r)})
	})
	h("GET /api/v1/assets/{id}", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.Asset(ctx(r), id(r), s.lang(r))
	})
	media := func(kind string) handler {
		return func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
			raw := r.URL.Query().Get("original") == "1"
			if raw && ses.user.Role != "admin" {
				return nil, core.ErrForbidden
			}
			vol, key, err := c.MediaFile(ctx(r), id(r), kind, raw)
			if err != nil {
				return nil, err
			}
			f, err := c.Files.Open(vol, key)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			ct := map[string]string{".mp4": "video/mp4", ".mov": "video/quicktime", ".mkv": "video/x-matroska", ".webm": "video/webm", ".jpg": "image/jpeg"}[filepath.Ext(key)]
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-store")
			http.ServeContent(w, r, "", time.Time{}, f)
			return nil, nil
		}
	}
	h("GET /api/v1/assets/{id}/media", media("media"))
	h("GET /api/v1/assets/{id}/thumbnail", media("thumbnail"))
	h("POST /api/v1/assets/{id}/pin", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Pinned bool `json:"pinned"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return in, c.SetPinned(ctx(r), ses.user.ID, id(r), in.Pinned)
	})
	a("POST /api/v1/assets/{id}/evict", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.Evict(ctx(r), ses.user.ID, id(r))
	})
	a("POST /api/v1/assets/{id}/erase", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.Erase(ctx(r), ses.user.ID, id(r))
	})
	a("POST /api/v1/assets/{id}/reprocess", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Processors []string `json:"processors"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.Reprocess(ctx(r), ses.user.ID, id(r), in.Processors)
	})

	h("GET /api/v1/episodes", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		from, to, err := window(r, c, 7*24*time.Hour)
		if err != nil {
			return nil, err
		}
		return list(c.Episodes(ctx(r), s.lang(r), from, to, 50))
	})
	h("GET /api/v1/episodes/{id}", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.Episode(ctx(r), s.lang(r), id(r))
	})
	h("POST /api/v1/episodes/{id}/split", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			AssetID string `json:"asset_id"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return map[string]any{}, c.SplitEpisode(ctx(r), ses.user.ID, id(r), in.AssetID)
	})
	h("POST /api/v1/episodes/merge", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			EpisodeIDs []string `json:"episode_ids"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return map[string]any{}, c.MergeEpisodes(ctx(r), ses.user.ID, in.EpisodeIDs)
	})

	h("GET /api/v1/entities", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Entities(ctx(r)))
	})
	h("POST /api/v1/entities", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Kind    string   `json:"kind"`
			Name    string   `json:"name"`
			Aliases []string `json:"aliases"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return c.CreateEntity(ctx(r), ses.user.ID, in.Kind, in.Name, in.Aliases)
	})
	h("GET /api/v1/entities/{id}", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.EntityDetail(ctx(r), id(r))
	})
	a("POST /api/v1/entities/{id}/forget", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.Forget(ctx(r), ses.user.ID, id(r))
	})
	a("DELETE /api/v1/entities/{id}/samples/{sample}", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.RemoveSample(ctx(r), ses.user.ID, id(r), r.PathValue("sample"))
	})
	a("PUT /api/v1/entities/{id}/restrictions", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in core.Restrictions
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.Restrict(ctx(r), ses.user.ID, id(r), in)
	})
	a("POST /api/v1/entities/{id}/promote", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.Promote(ctx(r), ses.user.ID, id(r), in.Name)
	})
	h("POST /api/v1/entities/{id}/location", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Location string     `json:"location"`
			At       *time.Time `json:"at"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.StateLocation(ctx(r), ses.user.ID, id(r), in.Location, in.At)
	})
	h("GET /api/v1/transparency", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.Transparency(ctx(r))
	})
	h("GET /api/v1/coverage", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		q := r.URL.Query()
		from, err := parseTime(q.Get("from"))
		if err != nil {
			return nil, err
		}
		to, err := parseTime(q.Get("to"))
		if err != nil {
			return nil, err
		}
		end := c.Now()
		if to != nil {
			end = *to
		}
		start := end.Add(-24 * time.Hour)
		if from != nil {
			start = *from
		}
		return list(c.Coverage(ctx(r), start.UnixMilli(), end.UnixMilli(), q.Get("camera")))
	})
	h("GET /api/v1/assets/{id}/revisions", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Revisions(ctx(r), id(r), s.lang(r)))
	})
	a("POST /api/v1/reprocess", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in core.BatchReprocess
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		n, err := c.ReprocessMany(ctx(r), ses.user.ID, in)
		return map[string]int{"queued": n}, err
	})
	h("GET /api/v1/processors", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Processors(ctx(r)))
	})
	h("GET /api/v1/review", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		// Those named automatically are asked for only when somebody looks.
		items, err := c.ReviewQueue(ctx(r), r.URL.Query().Get("named") == "auto")
		if err != nil {
			return nil, err
		}
		automatic, err := c.NamedUnasked(ctx(r))
		if err != nil {
			return nil, err
		}
		recognising, err := c.Recognising(ctx(r))
		return map[string]any{"items": items, "next_cursor": nil, "recognising": recognising, "automatic": automatic}, err
	})
	h("GET /api/v1/review/doubts", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Doubts(ctx(r)))
	})
	h("GET /api/v1/tracks/{id}/picture", func(w http.ResponseWriter, r *http.Request, _ session) (any, error) {
		picture, err := c.PictureJPEG(ctx(r), id(r))
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(picture))
		return nil, nil
	})
	h("POST /api/v1/corrections/batch", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			TrackIDs []string `json:"track_ids"`
			EntityID *string  `json:"entity_id"`
			Category string   `json:"category"` // set instead of entity_id to correct what they are
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		if in.Category != "" {
			return map[string]any{}, c.Recategorise(ctx(r), ses.user.ID, in.TrackIDs, in.Category)
		}
		return map[string]any{}, c.NameTracks(ctx(r), ses.user.ID, in.TrackIDs, in.EntityID)
	})
	h("POST /api/v1/corrections", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in core.Correction
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		cid, err := c.Correct(ctx(r), ses.user.ID, in)
		return map[string]string{"id": cid}, err
	})

	h("POST /api/v1/ask", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Question  string `json:"question"`
			Language  string `json:"language"`
			SessionID string `json:"session_id"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		sid, err := c.Session(ctx(r), ses.user.ID, in.SessionID)
		if err != nil {
			return nil, err
		}
		out, err := c.Ask(ctx(r), ses.user.ID, sid, in.Question, in.Language)
		if err == nil {
			err = c.Record(ctx(r), in.Question, out)
		}
		return out, err
	})
	h("GET /api/v1/search", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		from, to, err := window(r, c, 100*365*24*time.Hour)
		if err != nil {
			return nil, err
		}
		return c.Search(ctx(r), s.lang(r), r.URL.Query().Get("q"), from, to, 20)
	})
	h("GET /api/v1/state", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		seen, err := c.LastSeen(ctx(r))
		if err != nil {
			return nil, err
		}
		present := []core.Belief{}
		for _, b := range seen {
			if b.Status == "current" {
				present = append(present, b)
			}
		}
		return map[string]any{"presence": present, "last_seen": seen}, nil
	})
	h("GET /api/v1/patterns", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Patterns(ctx(r)))
	})
	h("GET /api/v1/insights", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Insights(ctx(r), s.lang(r)))
	})
	h("POST /api/v1/insights/{id}/dismiss", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return map[string]any{}, c.Dismiss(ctx(r), id(r))
	})
	h("GET /api/v1/digest", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.Digest(ctx(r), r.URL.Query().Get("date"), s.lang(r))
	})
	h("POST /api/v1/digest/story", func(w http.ResponseWriter, r *http.Request, _ session) (any, error) {
		var in struct {
			Date string `json:"date"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return map[string]any{}, c.RequestStory(ctx(r), in.Date)
	})
	h("GET /api/v1/notes", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Notes(ctx(r), 100))
	})
	type noteIn struct {
		Kind       string      `json:"kind"`
		Text       string      `json:"text"`
		OccurredAt *time.Time  `json:"occurred_at"`
		Items      []core.Item `json:"items"`
	}
	h("POST /api/v1/notes", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in noteIn
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		nid, err := c.AddNote(ctx(r), ses.user.ID, in.Kind, in.Text, in.OccurredAt, in.Items)
		return map[string]string{"id": nid}, err
	})
	h("POST /api/v1/notes/{id}/revise", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in noteIn
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		nid, err := c.ReviseNote(ctx(r), ses.user.ID, id(r), in.Text, in.Items)
		return map[string]string{"id": nid}, err
	})
	h("POST /api/v1/receipts", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		nid, err := c.AddReceipt(ctx(r), ses.user.ID, http.MaxBytesReader(w, r.Body, 11<<20))
		return map[string]string{"id": nid}, err
	})
	h("GET /api/v1/receipts", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Receipts(ctx(r)))
	})
	h("GET /api/v1/receipts/{id}/image", func(w http.ResponseWriter, r *http.Request, _ session) (any, error) {
		vol, key, kind, err := c.ReceiptImage(ctx(r), id(r))
		if err != nil {
			return nil, err
		}
		f, err := c.Files.Open(vol, key)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Cache-Control", "no-store")
		_, err = io.Copy(w, f)
		return nil, err
	})
	h("POST /api/v1/receipts/{id}/confirm", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Items       []core.Item `json:"items"`
			PurchasedAt *time.Time  `json:"purchased_at"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		nid, err := c.ConfirmReceipt(ctx(r), ses.user.ID, id(r), in.Items, in.PurchasedAt)
		return map[string]string{"note_id": nid}, err
	})
	h("DELETE /api/v1/receipts/{id}", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.DeleteReceipt(ctx(r), ses.user.ID, id(r))
	})
	h("GET /api/v1/supplies", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		items, err := c.Supplies(ctx(r))
		if s.lang(r) == "uk" {
			for i := range items {
				items[i].Explanation = map[string]string{
					"likely_low":       "повідомляли, що закінчилося; пізнішої покупки не записано",
					"likely_available": "недавно записано покупку; витрачання не спостерігається",
					"unknown":          "куплено давно; витрачання не спостерігається",
				}[items[i].Status]
			}
		}
		return list(items, err)
	})

	h("GET /api/v1/privacy", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		pause, err := c.Pause(ctx(r))
		if err != nil {
			return nil, err
		}
		cams, err := c.Cameras(ctx(r))
		if err != nil {
			return nil, err
		}
		cloud, err := c.CloudStatus(ctx(r))
		return map[string]any{"pause": pause, "cameras": cams, "cloud": cloud,
			"visitor_retention_hours": c.Cfg.VisitorHours}, err
	})
	a("PUT /api/v1/privacy/pause", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Pause string `json:"pause"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return in, c.SetPause(ctx(r), ses.user.ID, in.Pause)
	})
	h("GET /api/v1/push/key", func(_ http.ResponseWriter, _ *http.Request, _ session) (any, error) {
		return map[string]any{"enabled": c.Push != nil, "public_key": c.PushKey()}, nil
	})
	h("POST /api/v1/push/subscriptions", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.Subscribe(ctx(r), ses.user.ID, in.Endpoint)
	})
	h("DELETE /api/v1/push/subscriptions", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return accepted, c.Unsubscribe(ctx(r), ses.user.ID, in.Endpoint)
	})
	h("GET /api/v1/notifications", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return list(c.Notifications(ctx(r), ses.user.ID, s.lang(r)))
	})
	h("GET /api/v1/notifications/preferences", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return c.Preferences(ctx(r), ses.user.ID)
	})
	h("PUT /api/v1/notifications/preferences", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in core.Preferences
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return in, c.SetPreferences(ctx(r), ses.user.ID, in)
	})
	a("PUT /api/v1/privacy/cloud", func(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := body(w, r, &in); err != nil {
			return nil, err
		}
		return in, c.SetCloudRouting(ctx(r), ses.user.ID, in.Enabled)
	})
	a("GET /api/v1/privacy/cloud/dispatches", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.CloudDispatches(ctx(r)))
	})
	h("GET /api/v1/chat/sessions", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return list(c.ChatSessions(ctx(r), ses.user.ID))
	})
	h("GET /api/v1/chat/sessions/{id}", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return list(c.ChatTurns(ctx(r), ses.user.ID, id(r)))
	})
	h("DELETE /api/v1/chat/sessions/{id}", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.DeleteChat(ctx(r), ses.user.ID, id(r))
	})
	h("GET /api/v1/system", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return c.System(ctx(r), s.Version)
	})
	h("GET /api/v1/jobs", func(_ http.ResponseWriter, r *http.Request, _ session) (any, error) {
		return list(c.Jobs(ctx(r), r.URL.Query().Get("state"), 100))
	})
	a("POST /api/v1/jobs/{id}/retry", func(_ http.ResponseWriter, r *http.Request, ses session) (any, error) {
		return accepted, c.Retry(ctx(r), ses.user.ID, id(r))
	})
	h("GET /api/v1/events", s.events)

	s.workerRoutes(mux)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		var one int
		err := c.DB.Read.QueryRowContext(r.Context(), "SELECT 1").Scan(&one)
		for _, v := range c.Cfg.Volumes {
			err = errors.Join(err, c.Files.Check(v.Name))
		}
		if err != nil {
			writeJSON(w, 503, map[string]string{"status": "not ready"})
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ready"})
	})
	s.ringRoutes(a)
	s.setupRoutes(h, a)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { writeError(w, core.ErrNotFound) })
	mux.HandleFunc("/internal/", func(w http.ResponseWriter, _ *http.Request) { writeError(w, core.ErrNotFound) })
	mux.Handle("/", s.web())
	return headers(mux)
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; media-src 'self'; style-src 'self'; script-src 'self'; frame-ancestors 'none'")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// HomeNetwork limits a handler to what people use: the worker interface and
// metrics stay on the loopback listener.
func HomeNetwork(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := path.Clean(r.URL.Path); p == "/metrics" || p == "/internal" || strings.HasPrefix(p, "/internal/") {
			writeError(w, core.ErrNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// web serves the built app and falls back to index.html for client routes.
func (s *Server) web() http.Handler {
	dir := s.Core.Cfg.WebDir
	if dir == "" {
		return http.NotFoundHandler()
	}
	root := os.DirFS(dir)
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, core.ErrNotFound)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "."
		}
		if st, err := fs.Stat(root, name); err != nil || st.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, root, "index.html")
			return
		}
		if !strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// events streams identifiers only; clients fetch content with normal requests.
func (s *Server) events(w http.ResponseWriter, r *http.Request, ses session) (any, error) {
	fl, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming unsupported")
	}
	last, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if err != nil {
		if last, err = s.Core.LastEventSeq(r.Context()); err != nil {
			return nil, err
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, "retry: 3000\n\n")
	fl.Flush()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for n := 0; ; n++ {
		// Logout or account changes end the stream.
		if _, _, err := s.Core.SessionUser(r.Context(), ses.token); err != nil {
			return nil, nil
		}
		events, resync, err := s.Core.Events(r.Context(), last)
		if err != nil {
			return nil, nil
		}
		if resync {
			if last, err = s.Core.LastEventSeq(r.Context()); err != nil {
				return nil, nil
			}
			fmt.Fprintf(w, "id: %d\nevent: resync\ndata: {\"type\":\"resync\"}\n\n", last)
		}
		for _, e := range events {
			b, _ := json.Marshal(map[string]string{"type": e.Type, "ref": e.Ref})
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, b)
			last = e.Seq
		}
		if n%20 == 19 {
			fmt.Fprint(w, ": keep-alive\n\n")
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return nil, nil
		case <-tick.C:
		}
	}
}

// metrics exposes counts only, to loopback clients only.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() || r.Header.Get("X-Forwarded-For") != "" {
		writeError(w, core.ErrNotFound)
		return
	}
	metrics, err := s.Core.Metrics(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	for _, m := range metrics {
		var labels []string
		for k, v := range m.Labels {
			labels = append(labels, fmt.Sprintf("%s=%q", k, v))
		}
		slices.Sort(labels)
		fmt.Fprintf(w, "%s{%s} %d\n", m.Name, strings.Join(labels, ","), m.Value)
	}
	for _, v := range s.Core.Cfg.Volumes {
		if free, total, err := s.Core.Files.Free(v.Name); err == nil {
			fmt.Fprintf(w, "hearthmind_volume_free_bytes{volume=%q} %d\nhearthmind_volume_total_bytes{volume=%q} %d\n", v.Name, free, v.Name, total)
		}
	}
}
