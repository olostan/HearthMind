package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestAllowedEndpoints(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "k"), "mailto:a@b", []string{"fcm.googleapis.com", ".notify.windows.com"})
	if err != nil {
		t.Fatal(err)
	}
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/x":        true,
		"https://abc.notify.windows.com/w/1":           true,
		"http://fcm.googleapis.com/x":                  false,
		"https://127.0.0.1/x":                          false,
		"https://fcm.googleapis.com.evil.example/x":    false,
		"https://evilnotify.windows.com.example/x":     false,
		"https://fcm.googleapis.com:8443/x":            false,
		"https://user@fcm.googleapis.com/x":            false,
		"https://notify.windows.com.attacker.test/abc": false,
	} {
		if got := s.Allowed(endpoint); got != want {
			t.Errorf("Allowed(%q) = %v", endpoint, got)
		}
	}
}

func TestSendIsSignedAndEmpty(t *testing.T) {
	key := filepath.Join(t.TempDir(), "k")
	var status = http.StatusCreated
	var auth string
	var sent int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		sent = int64(len(b))
		w.WriteHeader(status)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	first, err := New(key, "mailto:a@b", []string{u.Hostname()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(key, "mailto:a@b", []string{u.Hostname()}) // same key reloaded
	if err != nil || s.PublicKey() != first.PublicKey() {
		t.Fatal("key not stable", err)
	}
	s.client = srv.Client()
	s.allowed = []string{u.Hostname()}
	// The test server listens on a random port.
	endpoint := "https://" + u.Hostname() + "/sub"
	s.client.Transport = rewrite{u.Host, srv.Client().Transport}
	if err := s.Send(context.Background(), endpoint, false); err != nil {
		t.Fatal(err)
	}
	if sent != 0 {
		t.Fatalf("payload of %d bytes", sent)
	}
	jwt := strings.TrimPrefix(strings.Split(auth, ", ")[0], "vapid t=")
	parts := strings.Split(jwt, ".")
	sig, _ := b64.DecodeString(parts[2])
	pub, _ := b64.DecodeString(s.PublicKey())
	x, y := new(big.Int).SetBytes(pub[1:33]), new(big.Int).SetBytes(pub[33:])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("bad signature")
	}
	var claims struct{ Aud string }
	raw, _ := b64.DecodeString(parts[1])
	if err := json.Unmarshal(raw, &claims); err != nil || claims.Aud != "https://"+u.Hostname() {
		t.Fatal("audience", claims.Aud, err)
	}
	status = http.StatusGone
	if err := s.Send(context.Background(), endpoint, true); err != ErrGone {
		t.Fatal(err)
	}
}

type rewrite struct {
	host string
	next http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Host = r.host
	return r.next.RoundTrip(req)
}
