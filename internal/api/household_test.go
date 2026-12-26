package api_test

import (
	"strings"
	"testing"
	"time"
)

type entityView struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	SampleRow []struct {
		ID string `json:"id"`
	} `json:"sample_list"`
	Stated []struct{ Location string } `json:"stated_locations"`
}

func TestSubjectRestrictionsStatementsAndTransparency(t *testing.T) {
	w := newWorld(t)
	w.camera("garden", "capture", "analysis", "identity")
	var visitor struct{ ID string }
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "visitor", "name": "Courier"}, 200, &visitor)
	url := "/api/v1/entities/" + visitor.ID

	w.call("POST", url+"/location", map[string]any{"location": "porch", "at": w.now.Add(-time.Minute)}, 202, nil)
	var state struct {
		Presence []struct{ Value, Basis string }
		LastSeen []struct{ Value, Basis string } `json:"last_seen"`
	}
	w.call("GET", "/api/v1/state", nil, 200, &state)
	if len(state.LastSeen) != 1 || state.LastSeen[0].Value != "porch" || state.LastSeen[0].Basis != "user_said" {
		t.Fatalf("%+v", state)
	}

	for _, q := range []string{"where was Courier?", "who is at home?"} {
		a := w.ask(q)
		if len(a.Statements) != 1 || a.Statements[0].Origin != "user_said" || !strings.Contains(a.Statements[0].Text, "porch") {
			t.Fatalf("%q: %+v", q, a)
		}
	}

	w.call("POST", url+"/promote", map[string]any{"name": "Sam"}, 202, nil)
	w.call("POST", url+"/promote", map[string]any{}, 422, nil)
	w.call("PUT", url+"/restrictions", map[string]bool{"no_identify": true, "no_routines": true}, 202, nil)
	var v entityView
	w.call("GET", url, nil, 200, &v)
	if v.Kind != "person" || v.Name != "Sam" || len(v.Stated) != 1 {
		t.Fatalf("%+v", v)
	}

	var tr struct {
		Cameras []struct {
			Processing []string `json:"processing"`
		}
		Subjects []struct {
			NoIdentify bool `json:"no_identify"`
		}
		Outbound struct{ Push bool }
	}
	w.call("GET", "/api/v1/transparency", nil, 200, &tr)
	if len(tr.Cameras) != 1 || len(tr.Cameras[0].Processing) != 3 || !tr.Subjects[0].NoIdentify || tr.Outbound.Push {
		t.Fatalf("%+v", tr)
	}
	var cov struct{ Items []any }
	w.call("GET", "/api/v1/coverage", nil, 200, &cov)

	// Only an administrator may change what is allowed about someone.
	w.login("adult")
	w.call("PUT", url+"/restrictions", map[string]bool{}, 403, nil)
}
