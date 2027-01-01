package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/olostan/HearthMind/internal/models"
)

func (w *world) post(path, body string, status int) (out map[string]string) {
	w.t.Helper()
	req, err := http.NewRequest("POST", w.srv.URL+path, strings.NewReader(body))
	w.ok(err)
	req.Header.Set("X-CSRF-Token", w.csrf)
	resp, err := w.http.Do(req)
	w.ok(err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		w.t.Fatalf("POST %s: %d %s", path, resp.StatusCode, b)
	}
	_ = json.NewDecoder(bytes.NewReader(b)).Decode(&out)
	return out
}

func TestReceipts(t *testing.T) {
	w := newWorld(t)
	w.post("/api/v1/receipts", "not an image", 422)
	id := w.post("/api/v1/receipts", "\xff\xd8\xffsynthetic receipt", 200)["id"]

	type receipt struct {
		State string
		Items []struct{ Name string }
	}
	one := func() receipt {
		var out struct{ Items []receipt }
		w.call("GET", "/api/v1/receipts", nil, 200, &out)
		if len(out.Items) != 1 {
			return receipt{}
		}
		return out.Items[0]
	}
	// Without a recognition service the upload simply waits.
	w.ok(w.c.ReadReceipts(w.ctx))
	if one().State != "pending" {
		t.Fatal(one())
	}
	ocr := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"model": "fake@1", "width": 1, "height": 1, "lines": []any{
			map[string]any{"text": "Молоко 42.90", "confidence": 0.95}, map[string]any{"text": "СУМА 42.90", "confidence": 0.99}}})
	}))
	defer ocr.Close()
	w.c.OCR = &models.OCR{URL: ocr.URL}
	w.ok(w.c.ReadReceipts(w.ctx))
	if r := one(); r.State != "read" || len(r.Items) != 1 || r.Items[0].Name != "молоко" {
		t.Fatalf("%+v", r)
	}
	supplies := func() (names []string) {
		var out struct {
			Items []struct{ Name, Status string }
		}
		w.call("GET", "/api/v1/supplies", nil, 200, &out)
		for _, s := range out.Items {
			names = append(names, s.Name+":"+s.Status)
		}
		return names
	}
	if len(supplies()) != 0 {
		t.Fatal("unconfirmed lines are not purchases:", supplies())
	}
	// Confirming twice revises the record instead of counting it twice.
	for _, name := range []string{"молоко", "milk"} {
		w.call("POST", "/api/v1/receipts/"+id+"/confirm", map[string]any{"items": []any{map[string]string{"name": name}}}, 200, nil)
	}
	if s := supplies(); len(s) != 1 || s[0] != "milk:likely_available" {
		t.Fatal(s)
	}
	w.call("DELETE", "/api/v1/receipts/"+id, nil, 202, nil)
	if len(supplies()) != 0 || one().State != "" {
		t.Fatal("deletion must remove the purchase record too", supplies())
	}
}
