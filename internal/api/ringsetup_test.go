package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestSystemCheckAndBackupSetup(t *testing.T) {
	w := newWorld(t)
	type check struct{ ID, Code, Status string }
	codes := func() map[string]string {
		var out struct{ Items []check }
		w.call("GET", "/api/v1/diagnostics", nil, 200, &out)
		m := map[string]string{}
		for _, c := range out.Items {
			m[c.ID] = c.Code
		}
		return m
	}
	before := codes()
	for id, want := range map[string]string{"backup": "backup.off", "worker": "worker.silent", "ring": "ring.down", "cameras": "cameras.none"} {
		if before[id] != want {
			t.Errorf("%s: %s, want %s", id, before[id], want)
		}
	}
	w.call("POST", "/api/v1/setup/backup", map[string]string{"dir": "relative"}, 422, nil)
	w.call("POST", "/api/v1/setup/backup", map[string]string{"dir": filepath.Join(w.c.Cfg.DataDir, "inside")}, 422, nil)
	var out struct{ Key string }
	w.call("POST", "/api/v1/setup/backup", map[string]string{"dir": t.TempDir()}, 200, &out)
	if !strings.HasPrefix(out.Key, "AGE-SECRET-KEY-") {
		t.Fatal("no key returned")
	}
	_, err := w.c.RunBackup(w.ctx)
	w.ok(err)
	if got := codes()["backup"]; got != "backup.ok" {
		t.Errorf("backup after a run: %s", got)
	}
	w.login("adult")
	w.call("GET", "/api/v1/diagnostics", nil, 403, nil)
	w.call("GET", "/api/v1/overview", nil, 200, nil)
}

func TestChangePassword(t *testing.T) {
	w := newWorld(t)
	w.call("POST", "/api/v1/auth/password", map[string]string{"current": "wrong password!", "next": "another long one"}, 403, nil)
	w.call("POST", "/api/v1/auth/password", map[string]string{"current": "correct horse battery", "next": "short"}, 422, nil)
	w.call("POST", "/api/v1/auth/password", map[string]string{"current": "correct horse battery", "next": "another long one"}, 200, nil)
	w.call("GET", "/api/v1/auth/me", nil, 200, nil) // this session stays
	_, _, _, err := w.c.Login(w.ctx, "admin", "correct horse battery")
	if err == nil {
		t.Fatal("the old password still works")
	}
	_, _, _, err = w.c.Login(w.ctx, "admin", "another long one")
	w.ok(err)
}

func TestChoosingAModel(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	lock := filepath.Join(dir, "lock.json")
	w.ok(os.WriteFile(lock, []byte(`{"models":{
		"detector-rfdetr-nano":{"revision":"aaaaaaaaaaaaaaaa","files":{"m":{"size":1}}},
		"detector-dfine-s":{"revision":"bbbbbbbbbbbbbbbb","files":{"m":{"size":1}}}}}`), 0o600))
	w.c.Cfg.ModelCatalog = config.ModelCatalog{Lock: lock, Dir: dir}
	w.c.Cfg.Processors = map[string]config.Processor{"perceive": {Version: "2", ModelRev: "detector-rfdetr-nano@aaaaaaaaaaaa"}}
	choose := map[string]string{"role": "detector", "name": "detector-dfine-s"}
	w.call("PUT", "/api/v1/models", choose, 422, nil) // not downloaded
	w.ok(os.MkdirAll(filepath.Join(dir, "detector-dfine-s"), 0o700))
	w.ok(os.WriteFile(filepath.Join(dir, "detector-dfine-s", "m"), []byte("x"), 0o600))
	w.call("PUT", "/api/v1/models", choose, 200, nil)

	var roles struct {
		Items []struct{ Role, Selected string }
	}
	w.call("GET", "/api/v1/models", nil, 200, &roles)
	if len(roles.Items) != 1 || roles.Items[0].Selected != "detector-dfine-s" {
		t.Fatalf("roles: %+v", roles.Items)
	}
	got, err := w.c.Processors(w.ctx)
	w.ok(err)
	if got[0].ModelRev != "detector-dfine-s@bbbbbbbbbbbb" {
		t.Fatalf("rev: %s", got[0].ModelRev)
	}
	var chosen map[string]string
	w.call("GET", "/internal/v1/models", nil, 200, &chosen)
	if chosen["detector"] != "detector-dfine-s" {
		t.Fatalf("worker told %v", chosen)
	}
}
