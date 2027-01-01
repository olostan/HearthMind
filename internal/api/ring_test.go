package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHomeNetworkHidesInternalRoutes(t *testing.T) {
	h := HomeNetwork(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for path, want := range map[string]int{
		"/": 204, "/api/v1/cameras": 204, "/metrics": 404, "/internal/v1/jobs/claim": 404, "/x/../internal/v1": 404,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = path
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: got %d, want %d", path, w.Code, want)
		}
	}
}
