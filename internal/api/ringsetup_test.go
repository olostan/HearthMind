package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/olostan/HearthMind/internal/config"
)

func TestRingSetup(t *testing.T) {
	w := newWorld(t)
	var allowed []string
	adapter := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			rw.WriteHeader(401)
			return
		}
		var out any = map[string]any{}
		switch r.Method + " " + r.URL.Path {
		case "GET /status":
			out = map[string]any{"authenticated": true, "status": "ok", "allowed": allowed, "events": map[string]int{}}
		case "GET /cameras":
			out = map[string]any{"cameras": []map[string]any{{"ref": "123", "name": "Front", "has_subscription": true}}}
		case "PUT /cameras":
			var in struct{ Cameras []string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			allowed = in.Cameras
		}
		_ = json.NewEncoder(rw).Encode(out)
	}))
	t.Cleanup(adapter.Close)

	var status struct {
		Configured bool `json:"configured"`
	}
	w.call("GET", "/api/v1/ring", nil, 200, &status)
	if status.Configured {
		t.Fatal("reported as set up without an adapter")
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	w.ok(os.WriteFile(tokenFile, []byte("secret\n"), 0o600))
	w.c.Cfg.RingControl = config.RingControl{URL: adapter.URL, TokenFile: tokenFile}

	choose := map[string]any{"cameras": []map[string]any{{"ref": "123", "name": "Front", "selected": true, "identity": true}}}
	w.call("PUT", "/api/v1/ring/cameras", choose, 200, nil)
	w.call("PUT", "/api/v1/ring/cameras", choose, 200, nil) // repeating it adds nothing

	cams, err := w.c.Cameras(w.ctx)
	w.ok(err)
	if len(cams) != 1 || cams[0].SourceRef != "123" {
		t.Fatalf("cameras: %+v", cams)
	}
	p := cams[0].Policy
	if !p.Capture || !p.Analysis || !p.Identity || p.Audio || p.CloudText {
		t.Fatalf("policy: %+v", p)
	}
	if len(allowed) != 1 || allowed[0] != "123" {
		t.Fatalf("allowed: %v", allowed)
	}

	w.login("adult")
	w.call("GET", "/api/v1/ring", nil, 403, nil)
	w.call("PUT", "/api/v1/ring/cameras", choose, 403, nil)
}
