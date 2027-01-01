package core

import (
	"testing"

	"github.com/olostan/HearthMind/internal/config"
)

func TestNamesAreUsedUnaskedOnlyWhenTheMatchIsStrong(t *testing.T) {
	th := config.Identity{LikelyFace: 0.55, Margin: 0.05, AutoBody: 0.85, AutoMargin: 0.1}
	for _, c := range []struct {
		kind          string
		score, margin float64
		candidates    int
		want          bool
	}{
		{"face", 0.6, 0.2, 1, true},
		{"face", 0.5, 0.2, 2, false},
		{"body", 0.9, 0.2, 2, true},
		{"body", 0.84, 0.2, 2, false},
		{"body", 0.9, 0.05, 2, false},
		{"body", 0.99, 1, 1, false}, // nobody to confuse them with proves nothing
	} {
		if got := named(th, c.kind, c.score, c.margin, c.candidates); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
