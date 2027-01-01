package core

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// samplesFor scatters unit vectors around one direction per person.
func samplesFor(r *rand.Rand, person string, axis, n int) []sample {
	out := []sample{}
	for i := range n {
		v := make([]float32, 16)
		for j := range v {
			v[j] = float32(r.NormFloat64() * 0.15)
		}
		v[axis]++
		v[15] += 2 // what every picture of a room has in common
		var norm float64
		for _, x := range v {
			norm += float64(x * x)
		}
		for j := range v {
			v[j] = float32(float64(v[j]) / math.Sqrt(norm))
		}
		out = append(out, sample{entity: person, entityKind: "person", kind: "body", rev: "r", track: fmt.Sprint(person, i), vec: v, at: int64(i)})
	}
	return out
}

func TestClassifierLearnsFromLabelsAndSaysHowSure(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	// Far more labels of one person must not drown the others.
	train := append(samplesFor(r, "a", 0, 200), samplesFor(r, "b", 1, 12)...)
	train = append(train, samplesFor(r, "c", 2, 12)...)
	m := trainClassifier(train, "r", nil)
	if m == nil || len(m.classes) != 3 {
		t.Fatalf("%+v", m)
	}
	for k, person := range m.classes {
		right := 0
		for _, s := range samplesFor(r, person, k, 50) {
			p := m.probabilities(s.vec)
			if p[k] > 0.8 {
				right++
			}
		}
		if right < 45 {
			t.Errorf("%s: only %d of 50", person, right)
		}
	}
	if again := trainClassifier(train, "r", m); again != m {
		t.Error("unchanged samples were trained on again")
	}
	if m.probabilities([]float32{1, 0}) != nil {
		t.Error("a vector of another model got an answer")
	}
}

func TestClassifierStaysSilentWithTooFewLabels(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	one := samplesFor(r, "a", 0, 40)
	if trainClassifier(append(one, samplesFor(r, "b", 1, classifyMin-1)...), "r", nil) != nil {
		t.Error("trained with one person only known well enough")
	}
	if trainClassifier(append(one, samplesFor(r, "b", 1, 40)...), "other", nil) != nil {
		t.Error("used vectors of another model revision")
	}
}

func TestServiceRetrainsInTheBackground(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	samples := append(samplesFor(r, "a", 0, 20), samplesFor(r, "b", 1, 20)...)
	c := &Core{Deferred: true}
	first := c.classifierFor(samples, "r")
	if first == nil {
		t.Fatal("the first model must be trained at once")
	}
	c.trainedAt["r"] = time.Time{}
	more := append(samples, samplesFor(r, "c", 2, 20)...)
	if got := c.classifierFor(more, "r"); got != first {
		t.Fatal("the caller waited for retraining")
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		c.trainMu.Lock()
		m := c.trained["r"]
		c.trainMu.Unlock()
		if len(m.classes) == 3 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never retrained")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
