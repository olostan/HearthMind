package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReprocessRevisionsRegistryAndDiagnostics(t *testing.T) {
	w := newWorld(t)
	w.camera("secretgarden", "capture", "analysis")
	id := w.importClip("secretgarden", w.now.Add(-time.Hour))
	w.process("dog")

	var q struct{ Queued int }
	w.call("POST", "/api/v1/reprocess", map[string]any{"processors": []string{"perceive"}}, 200, &q)
	if q.Queued != 1 {
		t.Fatal(q)
	}
	w.process("cat")
	var revs struct {
		Items []struct {
			Processor, Status string
			Categories        map[string]int
		}
	}
	w.call("GET", "/api/v1/assets/"+id+"/revisions", nil, 200, &revs)
	seen := map[string]int{}
	for _, r := range revs.Items {
		if r.Processor == "perceive" {
			seen[r.Status] += r.Categories["dog"] + 10*r.Categories["cat"]
		}
	}
	if seen["superseded"] != 1 || seen["current"] != 10 {
		t.Fatalf("%+v", revs)
	}
	var procs struct{ Items []struct{ Name string } }
	w.call("GET", "/api/v1/processors", nil, 200, &procs)
	d, err := w.c.Diagnostics(context.Background(), "test")
	w.ok(err)
	b, err := json.Marshal(d)
	w.ok(err)
	for _, private := range []string{"secretgarden", w.c.Cfg.DataDir, id} {
		if strings.Contains(string(b), private) {
			t.Fatal("diagnostics leaks", private)
		}
	}
	w.login("adult")
	w.call("POST", "/api/v1/reprocess", map[string]any{"processors": []string{"perceive"}}, 403, nil)
}
