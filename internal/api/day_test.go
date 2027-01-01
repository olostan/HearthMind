package api_test

import (
	"testing"
	"time"
)

func TestDayShowsRecordingsAndWhoWasSeen(t *testing.T) {
	w := newWorld(t)
	w.camera("yard", "capture", "analysis")
	id := w.importClip("yard", w.now.Add(-time.Hour))
	for j := w.claim("probe"); j != nil; j = w.claim("probe") {
		w.upload(j, "thumbnail.jpg")
		w.complete(j, map[string]any{"duration_ms": 10000, "width": 640, "height": 360, "video_codec": "h264", "audio_codec": nil,
			"fps": 15, "has_audio": false, "browser_playable": true,
			"artifacts": []any{map[string]any{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": 0}}}, 200)
	}
	var got struct {
		Date  string `json:"date"`
		Clips []struct {
			AssetID string `json:"asset_id"`
			At      int64  `json:"at"`
			Who     []any  `json:"who"`
		} `json:"clips"`
		Cameras []any `json:"cameras"`
	}
	// With no date, the latest day that has a recording.
	w.call("GET", "/api/v1/day", nil, 200, &got)
	if len(got.Clips) != 1 || got.Clips[0].AssetID != id || got.Clips[0].Who == nil || len(got.Cameras) != 1 || got.Date == "" {
		t.Fatalf("%+v", got)
	}
	w.call("GET", "/api/v1/day?date=2001-01-01", nil, 200, &got)
	if len(got.Clips) != 0 {
		t.Fatalf("another day has clips: %+v", got)
	}
	w.call("GET", "/api/v1/day?date=yesterday", nil, 422, nil)
}
