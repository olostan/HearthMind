package core

// A small classifier over appearance vectors, trained on what the household has
// labelled. Comparing with the single most similar picture let one odd crop or
// one wrong label decide; weighing all of them does markedly better (ADR-0012).

import (
	"hash/fnv"
	"io"
	"math"
	"slices"
)

const (
	// classifyMin is how many labelled sightings a person needs before the
	// classifier speaks about them; with fewer it has nothing to generalise from.
	classifyMin = 8
	// classifyMax keeps the newest samples of each person, to bound training time.
	classifyMax = 1500
	// classifyC is the inverse of the L2 penalty, as measured on labelled clips.
	classifyC          = 10.0
	classifyIterations = 300
	// possibleProbability is the least worth showing as a suggestion.
	possibleProbability = 0.35
)

type classifier struct {
	key     uint64
	classes []string
	mean    []float64
	w       [][]float64
	b       []float64
}

// trainClassifier fits multinomial logistic regression to the appearance
// samples of one model revision. It returns nil unless at least two people have
// enough of them. The same samples give the same classifier.
func trainClassifier(samples []sample, rev string, previous *classifier) *classifier {
	set := prepareTraining(samples, rev)
	switch {
	case set == nil:
		return nil
	case previous != nil && previous.key == set.key:
		return previous
	}
	return set.fit()
}

// trainingSet is what a classifier is fitted to; key tells two apart.
type trainingSet struct {
	x       [][]float32
	y       []int
	classes []string
	key     uint64
}

func prepareTraining(samples []sample, rev string) *trainingSet {
	by := map[string][]sample{}
	for _, s := range samples {
		if s.kind == "body" && s.rev == rev && s.entityKind != "pet" {
			by[s.entity] = append(by[s.entity], s)
		}
	}
	var classes []string
	for id, list := range by {
		if len(list) >= classifyMin {
			classes = append(classes, id)
		}
	}
	if len(classes) < 2 {
		return nil
	}
	slices.Sort(classes)
	var x [][]float32
	var y []int
	h := fnv.New64a()
	_, _ = io.WriteString(h, rev)
	for k, id := range classes {
		list := by[id]
		slices.SortFunc(list, func(a, b sample) int {
			if a.at != b.at {
				return int(min(max(b.at-a.at, -1), 1))
			}
			return slices.Compare([]byte(a.track), []byte(b.track))
		})
		for _, s := range list[:min(len(list), classifyMax)] {
			if len(x) > 0 && len(s.vec) != len(x[0]) {
				continue
			}
			x, y = append(x, s.vec), append(y, k)
			_, _ = io.WriteString(h, id+s.track)
		}
	}
	return &trainingSet{x, y, classes, h.Sum64()}
}

func (s *trainingSet) fit() *classifier {
	x, y, classes, key := s.x, s.y, s.classes, s.key
	n, d, k := len(x), len(x[0]), len(classes)
	m := &classifier{key: key, classes: classes, mean: make([]float64, d), b: make([]float64, k), w: make([][]float64, k)}
	for _, row := range x {
		for j, v := range row {
			m.mean[j] += float64(v) / float64(n)
		}
	}
	centred := make([][]float64, n)
	var radius float64
	for i, row := range x {
		centred[i] = make([]float64, d)
		for j, v := range row {
			centred[i][j] = float64(v) - m.mean[j]
			radius += centred[i][j] * centred[i][j] / float64(n)
		}
	}
	// Everyone counts equally, however often they were labelled.
	count := make([]float64, k)
	for _, c := range y {
		count[c]++
	}
	weight := make([]float64, k)
	for c := range weight {
		weight[c] = float64(n) / (float64(k) * count[c])
	}

	// Accelerated gradient descent with a fixed step from the curvature bound.
	step := 1 / (0.5*float64(n)*(radius+1) + 1/classifyC)
	zeros := func() [][]float64 {
		out := make([][]float64, k)
		for c := range out {
			out[c] = make([]float64, d+1)
		}
		return out
	}
	cur, look, grad := zeros(), zeros(), zeros()
	p := make([]float64, k)
	momentum := 1.0
	for range classifyIterations {
		for c := range grad {
			for j := range grad[c] {
				grad[c][j] = 0
				if j < d {
					grad[c][j] = look[c][j] / classifyC
				}
			}
		}
		for i, row := range centred {
			for c := range p {
				p[c] = look[c][d]
				for j, v := range row {
					p[c] += look[c][j] * v
				}
			}
			softmax(p)
			for c := range p {
				e := p[c]
				if c == y[i] {
					e--
				}
				e *= weight[y[i]]
				g := grad[c]
				for j, v := range row {
					g[j] += e * v
				}
				g[d] += e
			}
		}
		next := (1 + math.Sqrt(1+4*momentum*momentum)) / 2
		carry := (momentum - 1) / next
		momentum = next
		for c := range cur {
			for j := range cur[c] {
				v := look[c][j] - step*grad[c][j]
				look[c][j] = v + carry*(v-cur[c][j])
				cur[c][j] = v
			}
		}
	}
	for c := range cur {
		m.w[c], m.b[c] = cur[c][:d], cur[c][d]
	}
	return m
}

func softmax(v []float64) {
	top := slices.Max(v)
	var sum float64
	for i := range v {
		v[i] = math.Exp(v[i] - top)
		sum += v[i]
	}
	for i := range v {
		v[i] /= sum
	}
}

// probabilities says how likely each class is for one vector, or nil if the
// vector is not of the size it was trained on.
func (m *classifier) probabilities(vec []float32) []float64 {
	if m == nil || len(vec) != len(m.mean) {
		return nil
	}
	p := make([]float64, len(m.classes))
	for c := range p {
		p[c] = m.b[c]
		for j, v := range vec {
			p[c] += m.w[c][j] * (float64(v) - m.mean[j])
		}
	}
	softmax(p)
	return p
}
