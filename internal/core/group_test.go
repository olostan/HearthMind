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
