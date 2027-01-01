package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/olostan/HearthMind/internal/core"
)

func (s *Server) worker(h func(w http.ResponseWriter, r *http.Request, name string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeError(w, core.ErrAuth)
			return
		}
		name, err := s.Core.WorkerName(r.Context(), token)
		if err != nil {
			writeError(w, err)
			return
		}
		if err := h(w, r, name); err != nil {
			writeError(w, err)
		}
	}
}

func generation(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get("generation"), 10, 64)
	return n
}

func (s *Server) workerRoutes(mux *http.ServeMux) {
	c := s.Core
	type req struct {
		Generation int64           `json:"generation"`
		Result     json.RawMessage `json:"result"`
		Class      string          `json:"class"`
		Message    string          `json:"message"`
		Reason     string          `json:"reason"`
	}
	read := func(w http.ResponseWriter, r *http.Request) (req, error) {
		var in req
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&in); err != nil {
			return in, core.ErrInvalid
		}
		return in, nil
	}
	mux.Handle("GET /internal/v1/models", s.worker(func(w http.ResponseWriter, r *http.Request, _ string) error {
		chosen, err := c.ChosenModels(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, chosen)
		}
		return err
	}))
	mux.Handle("POST /internal/v1/jobs/claim", s.worker(func(w http.ResponseWriter, r *http.Request, name string) error {
		var in struct {
			Processors []core.Capability `json:"processors"`
		}
		if err := body(w, r, &in); err != nil {
			return err
		}
		for _, p := range in.Processors {
			if p.Name == "describe" {
				return core.ErrForbidden // runs inside the core
			}
		}
		job, err := c.Claim(r.Context(), name, in.Processors)
		if err != nil {
			return err
		}
		if job == nil {
			// Tells the worker that its queue is waiting, not empty.
			if until, err := c.GPUHeldUntil(r.Context(), c.DB.Read); err == nil && !until.IsZero() {
				w.Header().Set("X-HearthMind-Held", "gpu")
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		writeJSON(w, 200, map[string]any{"job": job})
		return nil
	}))
	mux.Handle("GET /internal/v1/jobs/{id}/input/{input}", s.worker(func(w http.ResponseWriter, r *http.Request, name string) error {
		f, err := c.OpenInput(r.Context(), name, r.PathValue("id"), generation(r), r.PathValue("input"))
		if err != nil {
			return err
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, f)
		return nil
	}))
	mux.Handle("PUT /internal/v1/jobs/{id}/artifacts/{name}", s.worker(func(w http.ResponseWriter, r *http.Request, name string) error {
		sum, err := c.PutArtifact(r.Context(), name, r.PathValue("id"), generation(r), r.PathValue("name"), io.Reader(r.Body))
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, map[string]string{"sha256": sum})
		return nil
	}))
	action := func(verb string, fn func(r *http.Request, name string, in req) (any, error)) {
		mux.Handle("POST /internal/v1/jobs/{id}/"+verb, s.worker(func(w http.ResponseWriter, r *http.Request, name string) error {
			in, err := read(w, r)
			if err != nil {
				return err
			}
			out, err := fn(r, name, in)
			if err != nil {
				return err
			}
			writeJSON(w, 200, out)
			return nil
		}))
	}
	ok := map[string]any{}
	action("heartbeat", func(r *http.Request, name string, in req) (any, error) {
		return map[string]int{"lease_seconds": int(c.Cfg.LeaseTTL.Std() / time.Second)}, c.Heartbeat(r.Context(), name, r.PathValue("id"), in.Generation)
	})
	action("complete", func(r *http.Request, name string, in req) (any, error) {
		return ok, c.Complete(r.Context(), name, r.PathValue("id"), in.Generation, in.Result, "", "")
	})
	action("fail", func(r *http.Request, name string, in req) (any, error) {
		return ok, c.Fail(r.Context(), name, r.PathValue("id"), in.Generation, in.Class, in.Message)
	})
	action("release", func(r *http.Request, name string, in req) (any, error) {
		return ok, c.Release(r.Context(), name, r.PathValue("id"), in.Generation, in.Reason)
	})
}
