package compute

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNoneSerialisesAndReportsBusy(t *testing.T) {
	ctx := context.Background()
	n := &None{}
	g, err := n.Acquire(ctx, Request{Resource: "llm"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Acquire(ctx, Request{Resource: "llm", Wait: 10 * time.Millisecond}); !errors.Is(err, ErrBusy) {
		t.Fatalf("want busy, got %v", err)
	}
	g.Release()
	g.Release() // idempotent
	if g.Context.Err() == nil {
		t.Fatal("released grant context must be cancelled")
	}
	g2, err := n.Acquire(ctx, Request{Resource: "llm"})
	if err != nil {
		t.Fatal(err)
	}
	g2.Release()
}

func TestLeasedFailsClosedWhenUnreachable(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	_, err := (&Leased{URL: url, Owner: "t"}).Acquire(context.Background(), Request{Resource: "llm"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want unavailable, got %v", err)
	}
}

// startDaemon runs a private real resource-leased. Set RESOURCE_LEASED_BIN.
func startDaemon(t *testing.T) (string, *exec.Cmd) {
	t.Helper()
	bin := os.Getenv("RESOURCE_LEASED_BIN")
	if bin == "" {
		t.Skip("RESOURCE_LEASED_BIN not set")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	body := "http: " + addr + "\nsocket: " + filepath.Join(dir, "s.sock") + "\nhistory_file: \"\"\nresources:\n  gpu1:\n    env: {CUDA_VISIBLE_DEVICES: \"1\"}\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "daemon", "--config", cfg)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	for range 100 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return "http://" + addr, cmd
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("daemon did not start")
	return "", nil
}

func TestLeasedContract(t *testing.T) {
	url, daemon := startDaemon(t)
	ctx := context.Background()
	c := &Leased{URL: url, Owner: "hearthmind-test"}
	g, err := c.Acquire(ctx, Request{Resource: "gpu1", Priority: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Env["CUDA_VISIBLE_DEVICES"] != "1" {
		t.Fatalf("grant env = %v", g.Env)
	}
	// Busy without waiting, and busy after a queued wait.
	for _, wait := range []time.Duration{0, 200 * time.Millisecond} {
		if _, err := c.Acquire(ctx, Request{Resource: "gpu1", Priority: "high", Wait: wait}); !errors.Is(err, ErrBusy) {
			t.Fatalf("wait %v: want busy, got %v", wait, err)
		}
	}
	// A queued waiter is granted when the holder releases.
	got := make(chan error, 1)
	go func() {
		g2, err := c.Acquire(ctx, Request{Resource: "gpu1", Priority: "normal", Wait: 5 * time.Second})
		g2.Release()
		got <- err
	}()
	time.Sleep(100 * time.Millisecond)
	g.Release()
	if err := <-got; err != nil {
		t.Fatalf("queued acquire: %v", err)
	}
	// Daemon death must cancel the grant.
	g3, err := c.Acquire(ctx, Request{Resource: "gpu1", Priority: "low", Wait: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer g3.Release()
	_ = daemon.Process.Kill()
	select {
	case <-g3.Context.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("lease loss not detected")
	}
}
