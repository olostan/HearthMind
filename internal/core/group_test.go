package core

import "testing"

func TestClusterGroupsLookalikesButNotPeopleSeenTogether(t *testing.T) {
	x, y := []float32{1, 0}, []float32{0, 1}
	hour := int64(3_600_000)
	all := []glimpse{
		{asset: "a", category: "person", end: 5000, body: x},
		{asset: "b", category: "person", at: hour, end: 5000, body: x},
		{asset: "a", category: "person", end: 5000, body: x},                // beside the first
		{asset: "c", category: "person", at: 48 * hour, end: 5000, body: x}, // other day: clothes prove nothing
		{asset: "d", category: "person", at: 48 * hour, end: 5000, face: y},
		{asset: "e", category: "person", at: 96 * hour, end: 5000, face: y}, // faces hold across days
		{asset: "f", category: "cat", end: 5000, body: x},
	}
	of := cluster(all)
	if of[0] != of[1] && of[2] != of[1] {
		t.Fatalf("the later sighting should join one of them: %v", of)
	}
	if of[0] == of[2] || of[3] == of[0] || of[4] != of[5] || of[6] == of[0] || of[6] == of[1] {
		t.Fatalf("wrong groups: %v", of)
	}
}

func TestVisitsJoinOneSubjectComingAndGoing(t *testing.T) {
	left, right := []box{{T: 0, X: 0.1, Y: 0.1, W: 0.2, H: 0.5}}, []box{{T: 0, X: 0.7, Y: 0.1, W: 0.2, H: 0.5}}
	min := int64(60_000)
	all := []glimpse{
		{asset: "a", camera: "c", category: "person", who: "d", end: 4000, boxes: left},
		{asset: "a", camera: "c", category: "person", start: 6000, end: 9000, boxes: left},               // carries on
		{asset: "a", camera: "c", category: "person", who: "d", end: 4000, boxes: left},                  // same body twice
		{asset: "a", camera: "c", category: "person", who: "d", end: 4000, boxes: right},                 // beside it
		{asset: "b", camera: "c", category: "person", who: "d", at: 8 * min, end: 4000, boxes: left},     // same visit
		{asset: "e", camera: "c", category: "person", who: "n", at: 9 * min, end: 4000, boxes: left},     // someone else
		{asset: "f", camera: "c", category: "person", who: "d", at: 60 * min, end: 4000, boxes: left},    // later
		{asset: "g", camera: "other", category: "person", who: "d", at: 8 * min, end: 4000, boxes: left}, // elsewhere
	}
	like := []int{0, 1, 2, 3, 4, 5, 6, 7}
	of := visits(all, like)
	if of[0] != of[1] || of[0] != of[2] || of[0] != of[4] {
		t.Fatalf("one visit expected: %v", of)
	}
	for _, i := range []int{3, 5, 6, 7} {
		if of[i] == of[0] {
			t.Fatalf("sighting %d joined the visit: %v", i, of)
		}
	}
}
