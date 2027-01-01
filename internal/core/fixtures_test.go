package core

import (
	"os"
	"testing"
)

// The fixtures shared with the workers must be what the core accepts.
func TestResultFixturesParse(t *testing.T) {
	for _, p := range []string{"probe", "perceive", "transcribe", "identify"} {
		raw, err := os.ReadFile("../../schemas/fixtures/result_" + p + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := parseResult(p, raw, Camera{}); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
