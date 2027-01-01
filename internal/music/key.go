package music

import (
	"math"
	"slices"
)

// KeySpan is a passage in one key.
type KeySpan struct {
	T0         float64 `json:"t0"`
	T1         float64 `json:"t1"`
	Name       string  `json:"name"`
	Confidence float64 `json:"confidence"`
	Runner     string  `json:"runnerUp"`
}

// Krumhansl and Kessler, 1982.
var (
	major = [12]float64{6.35, 2.23, 3.48, 2.33, 4.38, 4.09, 2.52, 5.19, 2.39, 3.66, 2.29, 2.88}
	minor = [12]float64{6.33, 2.68, 3.52, 5.38, 2.60, 3.53, 2.54, 4.75, 3.98, 2.69, 3.34, 3.17}
)

// function tells how well a triad establishes a key: by mode of the key, mode
// of the triad (0 major, 1 minor), and semitones from the tonic to its root.
// Tonic and dominant weigh most. The major dominant of a minor key separates
// it from the relative major.
var function = [2][2][12]float64{
	{
		{0: 1, 2: 0.25, 5: 0.8, 7: 0.9, 10: 0.2},
		{2: 0.5, 4: 0.4, 5: 0.2, 9: 0.55},
	}, {
		{0: 0.3, 1: 0.2, 3: 0.55, 5: 0.3, 7: 0.9, 8: 0.6, 10: 0.55},
		{0: 1, 5: 0.8, 7: 0.5},
	},
}

const keyStates = 24 // 12 major, 12 minor

func keyName(k int) string {
	if k >= 12 {
		return Names[k%12] + " minor"
	}
	return Names[k] + " major"
}

// triad is the inverse of the chord name: 0..11 major, 12..23 minor, or -1.
func triad(name string) int {
	if i := slices.Index(Names[:], name); i >= 0 {
		return i
	}
	if n := len(name); n > 1 && name[n-1] == 'm' {
		return 12 + slices.Index(Names[:], name[:n-1])
	}
	return -1
}

// keys finds the best sequence of keys. The overtones of a full mix distort its
// pitch classes, hence the function of chords counts more than the profile.
func (c *Chromagram) keys(chords []Chord, t1 float64) (Key, []KeySpan) {
	const (
		step   = 0.5
		around = 4.0 // s, on both sides
		change = 4.0 // what a new key must gain, in seconds of a perfect fit
	)
	out := Key{Name: "unknown", Tuning: round(100*c.Tuning, 0)}
	n := max(1, int((t1-c.T0)/step))
	fit, from := make([][keyStates]float64, n), make([][keyStates]int, n)
	var score [keyStates]float64
	heard, at := false, 0
	for i := range n {
		t := c.T0 + (float64(i)+0.5)*step
		for at+1 < len(chords) && chords[at].T1 <= t {
			at++
		}
		chord := triad(chords[at].Name)
		m, loud := c.mean(t-around, t+around)
		best := 0
		for k := range score {
			if score[k] > score[best] {
				best = k
			}
		}
		var next [keyStates]float64
		for k := range keyStates {
			if loud > 0 {
				heard = true
				profile := major
				if k >= 12 {
					profile = minor
				}
				var turned [12]float64
				for p := range turned {
					turned[(p+k)%12] = profile[p]
				}
				fit[i][k] = 0.5 * step * correlation(m[:], turned[:])
				if chord >= 0 {
					fit[i][k] += step * function[k/12][chord/12][(chord%12-k%12+12)%12]
				}
			}
			next[k], from[i][k] = score[k], k
			if v := score[best] - change; v > next[k] {
				next[k], from[i][k] = v, best
			}
			next[k] += fit[i][k]
		}
		score = next
	}
	if !heard {
		return out, []KeySpan{}
	}
	k := 0
	for s := range score {
		if score[s] > score[k] {
			k = s
		}
	}
	path := make([]int, n)
	for i := n - 1; i >= 0; i-- {
		path[i] = k
		k = from[i][k]
	}

	// judge compares the key with its best rival where the key was chosen.
	judge := func(key, a, b int) (confidence float64, runner string) {
		var sum [keyStates]float64
		for i := a; i < b; i++ {
			if path[i] == key {
				for s, v := range fit[i] {
					sum[s] += v
				}
			}
		}
		rival := -1
		for s, v := range sum {
			if s != key && (rival < 0 || v > sum[rival]) {
				rival = s
			}
		}
		if sum[key] > 0 {
			// A lead of a quarter is as clear as it gets.
			confidence = round(max(0, min(1, 4*(sum[key]-sum[rival])/sum[key])), 2)
		}
		return confidence, keyName(rival)
	}
	spans := []KeySpan{}
	var length [keyStates]int
	for a := 0; a < n; {
		b := a
		for b < n && path[b] == path[a] {
			b++
		}
		length[path[a]] += b - a
		s := KeySpan{T0: round(c.T0+float64(a)*step, 2), T1: round(c.T0+float64(b)*step, 2), Name: keyName(path[a])}
		if b == n {
			s.T1 = round(t1, 2)
		}
		s.Confidence, s.Runner = judge(path[a], a, b)
		spans = append(spans, s)
		a = b
	}
	main := 0
	for s, v := range length {
		if v > length[main] {
			main = s
		}
	}
	out.Name = keyName(main)
	out.Confidence, out.Runner = judge(main, 0, n)
	return out, spans
}

// keyOf is the key that covers most of a time range.
func keyOf(spans []KeySpan, t0, t1 float64) string {
	name, most := "unknown", 0.0
	for _, s := range spans {
		if v := math.Min(t1, s.T1) - math.Max(t0, s.T0); v > most {
			name, most = s.Name, v
		}
	}
	return name
}
