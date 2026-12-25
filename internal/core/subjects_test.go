package core

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func TestSubjectsAreNumberedOnFramesAndBoundToTracks(t *testing.T) {
	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, image.NewGray(image.Rect(0, 0, 320, 180)), nil); err != nil {
		t.Fatal(err)
	}
	s := []subject{{track: "aa"}, {track: "bb"}}
	s[0].boxes = append(s[0].boxes, struct {
		T int64   `json:"t_ms"`
		X float64 `json:"x"`
		Y float64 `json:"y"`
		W float64 `json:"w"`
		H float64 `json:"h"`
	}{1000, 0.1, 0.1, 0.3, 0.6})
	numbers := map[string]int{}
	marked := markSubjects(frame.Bytes(), 1100, s, numbers)
	if bytes.Equal(marked, frame.Bytes()) || numbers["aa"] != 1 || len(numbers) != 1 {
		t.Fatalf("want one marked subject: %v", numbers)
	}
	if got := markSubjects(frame.Bytes(), 5000, s, numbers); !bytes.Equal(got, frame.Bytes()) {
		t.Fatal("nobody there, frame must be untouched")
	}
	if w := where(1100, s, numbers); w != "P1 on the left" {
		t.Fatal(w)
	}
	if apartAtOnce(s[0], s[0]) || apartAtOnce(s[0], s[1]) {
		t.Fatal("one box, or no box, is not two places")
	}
	names := map[int]string{1: "Ann", 2: "Bo"}
	if got := introduce(names); got != " Known subjects: P1 is Ann; P2 is Bo. Write these names instead of their labels." {
		t.Fatal(got)
	}
	if got := unname("Ann, Ann and Annabel meet Bo's cat.", names); got != "P1, P1 and Annabel meet P2's cat." {
		t.Fatal(got)
	}
	got := bindSubjects("[P1] waves at P7. P1 sits.", numbers)
	if got != "{{t:aa}} waves at {{t:0}}. {{t:aa}} sits." {
		t.Fatal(got)
	}
	if got := capitalise("a person waits. probably Anna leaves."); got != "A person waits. Probably Anna leaves." {
		t.Fatal(got)
	}
}
