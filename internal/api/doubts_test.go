package api_test

import "testing"

func TestDoubtsAreEmptyUntilThereIsSomethingToCompare(t *testing.T) {
	w := newWorld(t)
	var got struct {
		Items []any `json:"items"`
	}
	w.call("GET", "/api/v1/review/doubts", nil, 200, &got)
	if got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("%+v", got)
	}
}
