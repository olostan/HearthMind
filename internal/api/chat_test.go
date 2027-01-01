package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/models"
)

type answer struct {
	SessionID  string `json:"session_id"`
	Mode       string
	Intent     string
	Statements []struct{ Text, Origin string }
}

func (w *world) askIn(q, session string) (a answer) {
	w.t.Helper()
	w.call("POST", "/api/v1/ask", map[string]string{"question": q, "session_id": session}, 200, &a)
	return a
}

func TestChatHistoryAndAskTools(t *testing.T) {
	w := newWorld(t)
	w.camera("front", "capture", "analysis")
	id := w.importClip("front", w.now.Add(-time.Hour))
	w.process("dog")

	a := w.askIn("was there a dog today?", "")
	why := w.askIn("why do you think so?", a.SessionID)
	if why.Intent != "explain" || len(why.Statements) == 0 || !strings.Contains(why.Statements[0].Text, "detector") {
		t.Fatalf("%+v", why)
	}
	if got := w.askIn("did anyone ring the doorbell?", a.SessionID); got.Intent != "sounds" || got.Statements[0].Origin != "unknown" {
		t.Fatalf("%+v", got)
	}
	if got := w.askIn("що змінилося?", a.SessionID); got.Intent != "changes" {
		t.Fatalf("%+v", got)
	}
	var turns struct{ Items []struct{ Question string } }
	w.call("GET", "/api/v1/chat/sessions/"+a.SessionID, nil, 200, &turns)
	if len(turns.Items) != 4 {
		t.Fatal(turns)
	}
	// Conversations are private to their owner.
	admin, csrf := w.http, w.csrf
	w.login("adult")
	w.call("GET", "/api/v1/chat/sessions/"+a.SessionID, nil, 404, nil)
	w.http, w.csrf = admin, csrf
	// Erasing evidence drops old answers that described it.
	w.call("POST", "/api/v1/assets/"+id+"/erase", map[string]any{}, 202, nil)
	w.call("GET", "/api/v1/chat/sessions/"+a.SessionID, nil, 200, &turns)
	if len(turns.Items) != 0 {
		t.Fatal("history survived erasure", turns)
	}
}

func TestCloudRoutingIsOptInAndMinimised(t *testing.T) {
	w := newWorld(t)
	w.camera("garden", "capture", "analysis")
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Олена", "aliases": []string{}}, 200, nil)
	var sent []string
	cloud := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = append(sent, string(b))
		_ = json.NewEncoder(rw).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
			"content": `{"intent":"last_seen","entity":"","time_phrase":"","query":""}`}}}})
	}))
	defer cloud.Close()

	// Nothing is configured, so it cannot be switched on.
	w.call("PUT", "/api/v1/privacy/cloud", map[string]bool{"enabled": true}, 422, nil)
	w.c.Cloud = &models.Cloud{URL: cloud.URL, Model: "m", APIKey: "k", Client: cloud.Client()}
	w.askIn("де Олену бачили востаннє?", "")
	if len(sent) != 0 {
		t.Fatal("configured is not enabled")
	}
	w.call("PUT", "/api/v1/privacy/cloud", map[string]bool{"enabled": true}, 200, nil)
	a := w.askIn("Where was Олену in the garden?", "")
	if a.Mode != "cloud_routed" || a.Intent != "last_seen" || len(sent) != 1 {
		t.Fatalf("%+v %v", a, sent)
	}
	for _, private := range []string{"Олен", "garden"} {
		if strings.Contains(sent[0], private) {
			t.Fatalf("%q left the house: %s", private, sent[0])
		}
	}
	w.askIn("call 050 123 45 67 about the dog", "")
	if len(sent) != 1 {
		t.Fatal("a question with a phone number must stay local")
	}
	var log struct{ Items []struct{ Sent string } }
	w.call("GET", "/api/v1/privacy/cloud/dispatches", nil, 200, &log)
	if len(log.Items) != 1 || !strings.Contains(log.Items[0].Sent, "NAME1") {
		t.Fatal(log)
	}
}
