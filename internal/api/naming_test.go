package api_test

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/core"
)

func TestNamingSeveralPeopleAtOnceFromTheirPictures(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "identity")
	first := w.importClip("yard", w.now.Add(-3*time.Hour))
	second := w.importClip("yard", w.now.Add(-2*time.Hour))
	for j := w.claim("probe"); j != nil; j = w.claim("probe") {
		w.upload(j, "thumbnail.jpg")
		w.complete(j, map[string]any{"duration_ms": 10000, "width": 640, "height": 360, "video_codec": "h264", "audio_codec": nil,
			"fps": 15, "has_audio": false, "browser_playable": true,
			"artifacts": []any{map[string]any{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": 0}}}, 200)
	}
	for j := w.claim("perceive"); j != nil; j = w.claim("perceive") {
		res := perceived("person")
		var frame bytes.Buffer
		w.ok(jpeg.Encode(&frame, image.NewGray(image.Rect(0, 0, 640, 360)), nil))
		req, err := http.NewRequest("PUT", fmt.Sprintf("%s/internal/v1/jobs/%s/artifacts/kf.jpg?generation=%d", w.srv.URL, j.ID, j.Generation), &frame)
		w.ok(err)
		req.Header.Set("Authorization", "Bearer "+w.token)
		resp, err := w.http.Do(req)
		w.ok(err)
		resp.Body.Close()
		if resp.StatusCode != 201 {
			t.Fatalf("upload: %d", resp.StatusCode)
		}
		res["keyframes"] = []any{map[string]any{"name": "kf.jpg", "t_ms": 0, "reason": "track_start"}}
		res["artifacts"] = []any{map[string]any{"name": "kf.jpg", "kind": "keyframe", "t_ms": 0}}
		w.complete(j, res, 200)
	}
	w.identify("face", 1)

	var queue struct {
		Items []core.ReviewItem `json:"items"`
	}
	w.call("GET", "/api/v1/review", nil, 200, &queue)
	if len(queue.Items) != 2 || queue.Items[0].Picture == nil || queue.Items[0].Picture.W != 0.2 {
		t.Fatalf("want two pictured people: %+v", queue.Items)
	}
	w.call("GET", "/api/v1/tracks/"+queue.Items[0].TrackID+"/picture", nil, 200, nil)
	w.call("GET", "/api/v1/tracks/nope/picture", nil, 404, nil)

	var anna core.Entity
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Anna"}, 200, &anna)
	ids := []string{queue.Items[0].TrackID, queue.Items[1].TrackID}
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{}, "entity_id": anna.ID}, 422, nil)
	// One bad track undoes the whole batch.
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{ids[0], "nope"}, "entity_id": anna.ID}, 404, nil)
	if got := w.asset(first).Tracks[0].Identities; len(got) != 0 {
		t.Fatalf("half a batch applied: %+v", got)
	}
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": ids, "entity_id": anna.ID}, 200, nil)
	for _, id := range []string{first, second} {
		if got := w.asset(id).Tracks[0].Identities; len(got) != 1 || got[0].Certainty != "confirmed" {
			t.Fatalf("not named: %+v", got)
		}
	}
	w.call("GET", "/api/v1/review", nil, 200, &queue)
	if len(queue.Items) != 0 {
		t.Fatalf("named people must leave the queue: %+v", queue.Items)
	}

	// Re-checking again must not keep adding suggestion rows.
	third := w.importClip("yard", w.now.Add(-time.Hour))
	w.process("person")
	w.identify("face", 1)
	count := func() (n int) {
		w.ok(w.c.DB.Read.QueryRow("SELECT count(*) FROM identity_hypotheses").Scan(&n))
		return n
	}
	before := count()
	track := w.asset(third).Tracks[0]
	if len(track.Identities) != 1 || track.Identities[0].Certainty != "likely" {
		t.Fatalf("want a suggestion: %+v", track.Identities)
	}
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": ids[:1], "entity_id": anna.ID}, 200, nil)
	if count() != before+1 {
		t.Fatalf("unchanged suggestions were rewritten: %d -> %d", before, count())
	}

	// A child taken for a dog is corrected and looked at again as a person.
	fourth := w.importClip("yard", w.now.Add(-20*time.Minute))
	w.process("dog")
	w.identify("pet", 3)
	dog := w.asset(fourth).Tracks[0]
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{dog.ID}, "category": "person"}, 200, nil)
	if got := w.asset(fourth).Tracks[0]; got.Category != "person" {
		t.Fatalf("category not corrected: %+v", got)
	}
	if w.claim("identify") == nil {
		t.Fatal("the clip must be looked at again")
	}
}
