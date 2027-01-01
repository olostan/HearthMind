// Package push sends Web Push wake-ups (RFC 8030) authenticated with VAPID
// (RFC 8292). Requests carry no payload, so no household content can reach the
// push service and no message encryption is needed.
package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// ErrGone means the subscription no longer exists and should be deleted.
var ErrGone = errors.New("push subscription gone")

type Sender struct {
	key     *ecdsa.PrivateKey
	public  string
	contact string
	allowed []string
	client  *http.Client
}

var b64 = base64.RawURLEncoding

// New loads the VAPID key, creating it on first use.
func New(keyPath, contact string, allowed []string) (*Sender, error) {
	der, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if der, err = x509.MarshalECPrivateKey(k); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(der); err != nil {
			f.Close()
			return nil, err
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	k, err := x509.ParseECPrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("VAPID key: %w", err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &Sender{key: k, public: b64.EncodeToString(pub), contact: contact, allowed: allowed,
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}, nil
}

// PublicKey is the application server key browsers subscribe with.
func (s *Sender) PublicKey() string { return s.public }

// Allowed reports whether an endpoint belongs to a known push service. Browsers
// supply the URL, so anything else would let a client steer requests from here.
func (s *Sender) Allowed(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || len(endpoint) > 2048 || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return slices.ContainsFunc(s.allowed, func(a string) bool {
		return host == a || strings.HasPrefix(a, ".") && strings.HasSuffix(host, a)
	})
}

func (s *Sender) token(endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": s.contact})
	if err != nil {
		return "", err
	}
	signing := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, t, err := ecdsa.Sign(rand.Reader, s.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	t.FillBytes(sig[32:])
	return signing + "." + b64.EncodeToString(sig), nil
}

// Send asks the push service to wake one browser. Errors never include the
// endpoint, which is a capability URL.
func (s *Sender) Send(ctx context.Context, endpoint string, urgent bool) error {
	if !s.Allowed(endpoint) {
		return ErrGone
	}
	jwt, err := s.token(endpoint, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return errors.New("push: bad endpoint")
	}
	urgency := "normal"
	if urgent {
		urgency = "high"
	}
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+s.public)
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", urgency)
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.New("push: service not reachable")
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	}
	return fmt.Errorf("push: service answered %d", resp.StatusCode)
}
