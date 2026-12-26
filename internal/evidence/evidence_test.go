package evidence

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestPutVerifiesAndNeverOverwrites(t *testing.T) {
	s := New(map[string]string{"hot": t.TempDir()})
	if _, _, err := s.Put("hot", "a/x", strings.NewReader("1"), ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("uninitialised volume must be unavailable, got %v", err)
	}
	if err := s.Init("hot"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Put("hot", "a/x", strings.NewReader("one"), "00"); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("wrong digest accepted: %v", err)
	}
	sum, n, err := s.Put("hot", "a/x", strings.NewReader("one"), "")
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if _, _, err := s.Put("hot", "a/x", strings.NewReader("one"), sum); err != nil {
		t.Fatalf("identical replay must succeed: %v", err)
	}
	if _, _, err := s.Put("hot", "a/x", strings.NewReader("two"), ""); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("different content must not overwrite: %v", err)
	}
	p, _ := s.Path("hot", "a/x")
	if b, _ := os.ReadFile(p); string(b) != "one" {
		t.Fatalf("content changed: %q", b)
	}
	for _, k := range []string{"", "..", "../x", "/etc/passwd", "a/../../x", `a\b`} {
		if _, err := s.Path("hot", k); err == nil {
			t.Errorf("unsafe key %q accepted", k)
		}
	}
}
