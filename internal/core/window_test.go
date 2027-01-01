package core

import (
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/config"
)

func TestDescriptionWindow(t *testing.T) {
	c := &Core{Cfg: &config.Config{}, Loc: time.UTC}
	for _, tc := range []struct {
		window string
		hour   int
		open   bool
	}{
		{"", 12, true}, {"01:00-07:00", 3, true}, {"01:00-07:00", 7, false}, {"01:00-07:00", 12, false},
		{"23:00-02:00", 23, true}, {"23:00-02:00", 1, true}, {"23:00-02:00", 12, false}, {"nonsense", 3, false},
	} {
		c.Cfg.ModelServer.DescribeHours = tc.window
		c.Now = func() time.Time { return time.Date(2026, 1, 1, tc.hour, 0, 0, 0, time.UTC) }
		if c.describeNow() != tc.open {
			t.Errorf("%q at %d:00: open=%v", tc.window, tc.hour, !tc.open)
		}
	}
}
