package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/olostan/HearthMind/internal/compute"
	"github.com/olostan/HearthMind/internal/models"
)

func TestVerifyActionsDropsUnsupportedClaims(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"v","architecture":{"input_modalities":["text","image"]}}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "choices": []any{map[string]any{"message": map[string]any{
			"content": `{"verdicts":[{"number":1,"supported":"yes"},{"number":2,"supported":"no"}]}`}}}})
	}))
	defer s.Close()
	c := &Core{Gateway: &models.Gateway{URL: s.URL, Trusted: true, Resource: "llm", Compute: &compute.None{}}}
	res := &DescribeResult{Actions: []Action{{Action: "opens door"}, {Action: "eats"}, {Action: "sits"}}}
	if err := c.verifyActions(context.Background(), models.Call{Preset: "v"}, res); err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 2 || res.Actions[0].Uncertain || res.Actions[1].Action != "sits" || !res.Actions[1].Uncertain {
		t.Fatalf("%+v", res.Actions)
	}
}

func TestEveryNamedCategoryCanBeAsked(t *testing.T) {
	for q, want := range map[string]string{"did a bicycle come?": "bicycle", "чи був велосипед": "bicycle", "any motorbike?": "motorcycle"} {
		if got := categoryIn(q); got != want {
			t.Errorf("%q = %q, want %q", q, got, want)
		}
	}
}
