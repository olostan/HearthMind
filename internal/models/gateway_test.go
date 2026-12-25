package models

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/olostan/HearthMind/internal/compute"
)

func server(t *testing.T, content string, calls *int) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"text","architecture":{"input_modalities":["text"]}}]}`))
			return
		}
		*calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m-1",
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	}))
	t.Cleanup(s.Close)
	return s
}

func TestGatewayPolicyAndSchema(t *testing.T) {
	ctx, calls := context.Background(), 0
	s := server(t, `{"intent":"x"}`, &calls)
	g := &Gateway{URL: s.URL, Resource: "llm", Compute: &compute.None{}}
	var out struct {
		Intent string `json:"intent"`
	}
	if _, err := g.JSON(ctx, Call{Preset: "text"}, &out); !errors.Is(err, ErrUnavailable) || calls != 0 {
		t.Fatalf("untrusted server must receive nothing: %v, calls %d", err, calls)
	}
	g.Trusted = true
	if _, err := g.JSON(ctx, Call{Preset: "text", Images: []Image{{JPEG: []byte{1}}}}, &out); !errors.Is(err, ErrUnavailable) || calls != 0 {
		t.Fatalf("text-only preset must not get frames: %v", err)
	}
	if _, err := g.JSON(ctx, Call{Preset: "missing"}, &out); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	model, err := g.JSON(ctx, Call{Preset: "text"}, &out)
	if err != nil || model != "m-1" || out.Intent != "x" {
		t.Fatal(model, out, err)
	}
	bad := server(t, `{"intent":"x","sql":"drop"}`, &calls)
	g2 := &Gateway{URL: bad.URL, Trusted: true, Resource: "llm", Compute: &compute.None{}}
	if _, err := g2.JSON(ctx, Call{Preset: "text"}, &out); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("unknown fields must be rejected: %v", err)
	}
}
