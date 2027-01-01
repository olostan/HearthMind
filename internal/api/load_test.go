package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/olostan/HearthMind/internal/core"
	"github.com/olostan/HearthMind/internal/db"
)

type timings struct {
	mu  sync.Mutex
	all map[string][]time.Duration
}

func (s *timings) measure(t *testing.T, name string, fn func() error) {
	start := time.Now()
	err := fn()
	d := time.Since(start)
	if err != nil {
		t.Errorf("%s: %v", name, err)
	}
	s.mu.Lock()
	s.all[name] = append(s.all[name], d)
	s.mu.Unlock()
}

// TestSQLiteLoad is the SQLite validation gate (ADR-0003): concurrent ingest,
// job claim/completion, reads and maintenance on a seeded history. It runs only
// with HM_LOAD=<number of seeded clips>.
func TestSQLiteLoad(t *testing.T) {
	seed, _ := strconv.Atoi(os.Getenv("HM_LOAD"))
	if seed <= 0 {
		t.Skip("set HM_LOAD=<clips> to run")
	}
	w := newWorld(t)
	w.camera("front", "capture", "analysis")
	end := w.now
	began := time.Now()
	for i := range seed {
		// About 40 clips a day, newest last.
		w.importClip("front", end.Add(-time.Duration(seed-i)*36*time.Minute))
		if i%50 == 49 {
			w.process("person", "dog", "car")
		}
	}
	w.process("person", "dog", "car")
	t.Logf("seeded %d clips in %s", seed, time.Since(began).Round(time.Second))

	// Queue a backlog for the concurrent workers.
	for i := range 200 {
		w.importClip("front", end.Add(time.Duration(i)*time.Second))
	}
	s := &timings{all: map[string][]time.Duration{}}
	stop := make(chan struct{})
	time.AfterFunc(20*time.Second, func() { close(stop) })
	var wg sync.WaitGroup
	loop := func(pause time.Duration, fn func(n int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				fn(n)
				time.Sleep(pause)
			}
		}()
	}
	for k := range 4 {
		worker := fmt.Sprintf("load-%d", k)
		loop(20*time.Millisecond, func(int) {
			var j *core.Job
			s.measure(t, "claim", func() (err error) {
				j, err = w.c.Claim(w.ctx, worker, []core.Capability{{Name: "perceive", Version: "2"}})
				return
			})
			if j == nil {
				return
			}
			raw, _ := json.Marshal(perceived("person", "dog", "car"))
			s.measure(t, "complete", func() error { return w.c.Complete(w.ctx, worker, j.ID, j.Generation, raw, "", "") })
		})
	}
	loop(50*time.Millisecond, func(int) {
		s.measure(t, "timeline", func() error { _, err := w.c.Timeline(w.ctx, core.TimelineQuery{Limit: 30}); return err })
	})
	loop(100*time.Millisecond, func(int) {
		s.measure(t, "search", func() error {
			_, err := w.c.Search(w.ctx, "en", "dog", 0, end.Add(24*time.Hour).UnixMilli(), 20)
			return err
		})
	})
	loop(200*time.Millisecond, func(int) {
		s.measure(t, "ask", func() error { _, err := w.c.Ask(w.ctx, "", "", "was there a dog this week?", "en"); return err })
	})
	loop(2*time.Second, func(int) {
		s.measure(t, "housekeeping", func() error { return w.c.Housekeeping(w.ctx) })
	})
	loop(5*time.Second, func(int) {
		s.measure(t, "cognition", func() error { return w.c.Cognize(w.ctx) })
	})
	loop(10*time.Second, func(n int) {
		dst := fmt.Sprintf("%s.load-%d", w.c.Cfg.Database, n)
		s.measure(t, "backup", func() error {
			return errors.Join(w.c.DB.Backup(w.ctx, dst), db.Verify(w.ctx, dst))
		})
	})
	wg.Wait()

	names := make([]string, 0, len(s.all))
	for n := range s.all {
		names = append(names, n)
	}
	slices.Sort(names)
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	for _, n := range names {
		d := s.all[n]
		slices.Sort(d)
		at := func(p float64) float64 { return ms(d[int(p*float64(len(d)-1))]) }
		t.Logf("%-13s n=%-5d p50=%8.1fms p95=%8.1fms p99=%8.1fms max=%8.1fms", n, len(d), at(.5), at(.95), at(.99), at(1))
	}
	if st, err := os.Stat(w.c.Cfg.Database); err == nil {
		t.Logf("database %.1f MiB", float64(st.Size())/(1<<20))
	}
	if st, err := os.Stat(w.c.Cfg.Database + "-wal"); err == nil {
		t.Logf("wal %.1f MiB", float64(st.Size())/(1<<20))
	}
}
