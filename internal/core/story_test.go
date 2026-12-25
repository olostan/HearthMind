package core

import (
	"testing"
	"time"
)

func TestStoryBlocksSplitByRoomPausePartAndSize(t *testing.T) {
	at := func(h, m int) int64 { return time.Date(2026, 1, 2, h, m, 0, 0, time.UTC).UnixMilli() }
	notes := []storyNote{{room: "a", at: at(5, 50)}, {room: "b", at: at(5, 55)}, {room: "a", at: at(5, 58)},
		{room: "a", at: at(6, 5)}, // morning begins
		{room: "a", at: at(9, 0)}} // after a pause
	for range blockNotes {
		notes = append(notes, storyNote{room: "a", at: at(9, 1)})
	}
	var sizes []int
	for _, b := range storyBlocks(notes, time.UTC) {
		sizes = append(sizes, len(b.notes))
	}
	if js(sizes) != "[2,1,1,20,1]" {
		t.Fatal(js(sizes))
	}
}
