package api_test

import (
	"bytes"
	"fmt"
	"github.com/olostan/HearthMind/internal/compute"
	"github.com/olostan/HearthMind/internal/models"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestOneFaceCarriesAPersonThroughTheHoursButClothesDoNotCrossDays(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "identity")
	var anna core.Entity
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Anna"}, 200, &anna)
	// embed gives the next clip one person with the listed appearances.
	clip := func(at time.Time, kinds map[string]int) string {
		id := w.importClip("yard", at)
		w.process("person")
		for j := w.claim("identify"); j != nil; j = w.claim("identify") {
			emb := []any{}
			for kind, hot := range kinds {
				emb = append(emb, map[string]any{"track_id": j.Params["tracks"].([]any)[0].(map[string]any)["track_id"],
					"kind": kind, "model": "m", "model_rev": "r1", "vector": vec(hot), "quality": 0.9})
			}
			w.complete(j, map[string]any{"embeddings": emb, "artifacts": []any{}}, 200)
		}
		return id
	}
	name := func(id string) {
		w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{w.asset(id).Tracks[0].ID}, "entity_id": anna.ID}, 200, nil)
	}
	// Named days ago by face, wearing other clothes (appearance 3).
	name(clip(w.now.Add(-60*time.Hour), map[string]int{"face": 1, "body": 3}))

	backTurned := clip(w.now.Add(-2*time.Hour), map[string]int{"body": 5})
	oldClothes := clip(w.now.Add(-110*time.Minute), map[string]int{"body": 3})
	if got := w.asset(oldClothes).Tracks[0].Identities; len(got) != 0 {
		t.Fatalf("clothes from another day must not count: %+v", got)
	}
	if got := w.asset(backTurned).Tracks[0].Identities; len(got) != 0 {
		t.Fatalf("nothing explains this yet: %+v", got)
	}
	// Today's face is recognised, and with it what she wears today, also earlier.
	clip(w.now.Add(-time.Hour), map[string]int{"face": 1, "body": 5})
	got := w.asset(backTurned).Tracks[0].Identities
	if len(got) != 1 || *got[0].Name != "Anna" || got[0].Certainty != "possible" {
		t.Fatalf("want Anna, only as possible: %+v", got)
	}
}

func TestDescriptionsNameSubjectsWithWhatIsKnownWhenRead(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "identity", "describe")
	id := w.importClip("yard", w.now.Add(-time.Hour))
	w.process("person")
	track := w.asset(id).Tracks[0].ID
	p := w.c.Cfg.Processors["describe"]
	early, err := w.c.Claim(w.ctx, "hearthd", []core.Capability{{Name: "describe", Version: p.Version, ModelRev: p.ModelRev}})
	w.ok(err)
	if early != nil {
		t.Fatal("described before recognition had run")
	}
	w.ok(exec1(w, "UPDATE jobs SET state='SUCCEEDED' WHERE processor='identify'"))
	j, err := w.c.Claim(w.ctx, "hearthd", []core.Capability{{Name: "describe", Version: p.Version, ModelRev: p.ModelRev}})
	w.ok(err)
	if j == nil {
		t.Fatal("no describe job")
	}
	token := "{{t:" + track + "}}"
	w.ok(w.c.Complete(w.ctx, "hearthd", j.ID, j.Generation, []byte(`{"description_en":"`+token+` sits down.","description_uk":"`+token+` sits.","actions":[]}`), "describe/6", "m"))
	read := func() (string, string) {
		a := w.asset(id)
		return a.Descriptions[0].Text, *a.Description
	}
	if full, short := read(); full != "A person sits down." || short != full {
		t.Fatalf("%q %q", full, short)
	}
	var anna core.Entity
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Anna"}, 200, &anna)
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{track}, "entity_id": anna.ID}, 200, nil)
	if full, _ := read(); full != "Anna sits down." {
		t.Fatalf("naming must change the old text: %q", full)
	}
	// A summary that says "a child" instead of using the label means the only
	// person the clip shows.
	w.ok(exec1(w, "UPDATE clip_descriptions SET text='A child plays, then the child lies down.' WHERE language='en'"))
	if full, short := read(); full != "Anna plays, then Anna lies down." || short != full {
		t.Fatalf("%q %q", full, short)
	}
	w.ok(exec1(w, "UPDATE clip_descriptions SET text='A child waves at another person.' WHERE language='en'"))
	if full, _ := read(); full != "A child waves at another person." {
		t.Fatalf("somebody else was renamed: %q", full)
	}
	w.ok(exec1(w, "UPDATE clip_descriptions SET text='"+token+" sits down.' WHERE language='en'"))
	var indexed int
	w.ok(w.c.DB.Read.QueryRow("SELECT count(*) FROM search_documents WHERE text LIKE '%Anna%'").Scan(&indexed))
	if indexed != 0 {
		t.Fatal("the search index must keep no names")
	}
	w.call("POST", "/api/v1/entities/"+anna.ID+"/forget", nil, 202, nil)
	if full, _ := read(); full != "A person sits down." {
		t.Fatalf("a forgotten name stayed: %q", full)
	}
}

func TestDayStoryIsWrittenOnRequestAndForgetsWhatItMust(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis", "identity", "describe")
	start := w.now.Add(-time.Hour)
	id := w.importClip("yard", start)
	w.process("person")
	track := w.asset(id).Tracks[0].ID
	p := w.c.Cfg.Processors["describe"]
	early, err := w.c.Claim(w.ctx, "hearthd", []core.Capability{{Name: "describe", Version: p.Version, ModelRev: p.ModelRev}})
	w.ok(err)
	if early != nil {
		t.Fatal("described before recognition had run")
	}
	w.ok(exec1(w, "UPDATE jobs SET state='SUCCEEDED' WHERE processor='identify'"))
	j, err := w.c.Claim(w.ctx, "hearthd", []core.Capability{{Name: "describe", Version: p.Version, ModelRev: p.ModelRev}})
	w.ok(err)
	w.ok(w.c.Complete(w.ctx, "hearthd", j.ID, j.Generation, []byte(`{"description_en":"{{t:`+track+`}} sits down.","description_uk":"x","actions":[]}`), "describe/6", "m"))
	var anna core.Entity
	w.call("POST", "/api/v1/entities", map[string]any{"kind": "person", "name": "Anna"}, 200, &anna)
	w.call("POST", "/api/v1/corrections/batch", map[string]any{"track_ids": []string{track}, "entity_id": anna.ID}, 200, nil)

	var asked []string
	model := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = rw.Write([]byte(`{"data":[{"id":"text"}]}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		_, _ = rw.Write([]byte(`{"model":"text","choices":[{"message":{"content":"{\"text\":\"Anna sat down, Annabel did not.\"}"}}]}`))
	}))
	defer model.Close()
	w.c.Gateway = &models.Gateway{URL: model.URL, Trusted: true, Resource: "llm", Compute: &compute.None{}}
	w.c.Cfg.ModelServer.Story = "text"

	date := start.In(w.c.Loc).Format(time.DateOnly)
	w.call("POST", "/api/v1/digest/story", map[string]any{"date": "soon"}, 422, nil)
	w.call("POST", "/api/v1/digest/story", map[string]any{"date": date}, 200, nil)
	did, err := w.c.StoryOne(w.ctx)
	w.ok(err)
	if !did || len(asked) != 1 || !strings.Contains(asked[0], "Anna sits down.") {
		t.Fatalf("want one call with named notes: %v %v", did, asked)
	}
	read := func() core.StoryView {
		var d struct {
			Story core.StoryView `json:"story"`
		}
		w.call("GET", "/api/v1/digest?date="+date, nil, 200, &d)
		return d.Story
	}
	s := read()
	if len(s.Paragraphs) != 1 || s.Paragraphs[0].Text != "Anna sat down, Annabel did not." || len(s.Paragraphs[0].Evidence) != 1 || s.State != "idle" {
		t.Fatalf("%+v", s)
	}
	w.call("POST", "/api/v1/entities/"+anna.ID+"/forget", nil, 202, nil)
	if got := read().Paragraphs[0].Text; got != "Someone sat down, Annabel did not." {
		t.Fatalf("a forgotten name stayed: %q", got)
	}
	w.ok(w.c.Erase(w.ctx, "test", id))
	if s := read(); len(s.Paragraphs) != 0 {
		t.Fatalf("a story outlived its clip: %+v", s)
	}
}

func exec1(w *world, query string) error {
	_, err := w.c.DB.Write.Exec(query)
	return err
}
