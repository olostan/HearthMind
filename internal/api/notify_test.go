package api_test

import (
	"testing"
	"time"
)

func TestNotifications(t *testing.T) {
	w := newWorld(t) // clock starts at 18:00 household time
	var prefs map[string]any
	w.call("GET", "/api/v1/notifications/preferences", nil, 200, &prefs)
	if prefs["quiet_from"] != "22:00" || prefs["digest_time"] != "" {
		t.Fatalf("defaults: %v", prefs)
	}
	w.call("PUT", "/api/v1/notifications/preferences", map[string]any{"quiet_from": "25:00", "quiet_to": "08:00", "muted": []string{}, "digest_time": ""}, 422, nil)
	// Push is off by default, so no browser may register.
	w.call("POST", "/api/v1/push/subscriptions", map[string]string{"endpoint": "https://fcm.googleapis.com/x"}, 422, nil)
	w.call("PUT", "/api/v1/notifications/preferences", map[string]any{"quiet_from": "22:00", "quiet_to": "08:00", "muted": []string{}, "digest_time": "18:00"}, 200, nil)

	list := func() (kinds []string) {
		var out struct {
			Items []struct{ Class, Kind, Title string }
		}
		w.call("GET", "/api/v1/notifications", nil, 200, &out)
		for _, n := range out.Items {
			kinds = append(kinds, n.Class+":"+n.Kind)
		}
		return kinds
	}
	w.ok(w.c.Notify(w.ctx))
	w.ok(w.c.Notify(w.ctx))
	digests := 0
	for _, k := range list() {
		if k == "digest:digest" {
			digests++
		}
	}
	if digests != 1 {
		t.Fatalf("digest once per day: %v", list())
	}

	w.call("POST", "/api/v1/notes", map[string]any{"kind": "ran_out", "text": "milk", "items": []any{map[string]string{"name": "milk"}}}, 200, nil)
	w.ok(w.c.Cognize(w.ctx))
	status := func() (s string) {
		w.ok(w.c.DB.Read.QueryRowContext(w.ctx, "SELECT status FROM notifications WHERE kind='restock' AND user_id=(SELECT id FROM users WHERE name='admin')").Scan(&s))
		return s
	}
	w.now = w.now.Add(5 * time.Hour) // 23:00, quiet
	w.ok(w.c.Notify(w.ctx))
	if status() != "pending" {
		t.Fatal("quiet hours must hold insights:", status())
	}
	w.now = w.now.Add(10 * time.Hour) // 09:00
	w.ok(w.c.Notify(w.ctx))
	if status() != "sent" {
		t.Fatal("insight after quiet hours:", status())
	}
}
