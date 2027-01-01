package music

import (
	"context"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Features are unit vectors of harmony and timbre every half a second.
func features(c *Chromagram, o *onsetCurve) [][]float64 {
	const step = 0.5
	n := int(float64(len(c.Frames)) * c.Hop / step)
	out := make([][]float64, n)
	for i := range out {
		t := c.T0 + float64(i)*step
		m, _ := c.mean(t, t+step)
		v := slices.Clone(m[:])
		a := min(len(o.bands)-1, int(float64(i)*step/o.hop))
		b := max(a+1, min(len(o.bands), int(float64(i+1)*step/o.hop)))
		for k := 0; k < fluxBands; k += 4 {
			s := 0.0
			for _, f := range o.bands[a:b] {
				for _, x := range f[k : k+4] {
					s += x
				}
			}
			v = append(v, s/float64(4*(b-a)))
		}
		out[i] = v
	}
	// Standardise, so that harmony and timbre are comparable.
	for k := 0; n > 0 && k < len(out[0]); k++ {
		mean, dev := 0.0, 0.0
		for _, v := range out {
			mean += v[k] / float64(n)
		}
		for _, v := range out {
			dev += (v[k] - mean) * (v[k] - mean) / float64(n)
		}
		for _, v := range out {
			// Variation below the floor is noise.
			v[k] = (v[k] - mean) / math.Sqrt(dev+0.01)
		}
	}
	return out
}

func cosine(a, b []float64) float64 {
	ab, aa, bb := 0.0, 0.0, 0.0
	for i := range a {
		ab, aa, bb = ab+a[i]*b[i], aa+a[i]*a[i], bb+b[i]*b[i]
	}
	if aa*bb == 0 {
		return 1
	}
	return ab / math.Sqrt(aa*bb)
}

// distance is the RMS difference; features have a deviation of 1.
func distance(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += (a[i] - b[i]) * (a[i] - b[i]) / float64(len(a))
	}
	return math.Sqrt(s)
}

// Similarity is the matrix of self-similarity, -1..1, every half a second.
func Similarity(ctx context.Context, p *media.PCM, t0, t1 float64) ([][]float64, error) {
	o, err := onsets(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	c, err := NewChromagram(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	return similarity(features(c, o)), nil
}

func similarity(f [][]float64) [][]float64 {
	m := make([][]float64, len(f))
	for i := range m {
		m[i] = make([]float64, len(f))
		for k := range i + 1 {
			m[i][k] = cosine(f[i], f[k])
			m[k][i] = m[i][k]
		}
	}
	return m
}

// sections are found by a checkerboard kernel over self-similarity (Foote,
// 2000); they get the same label if their mean features are alike. A change of key
// always starts a section.
func sections(c *Chromagram, o *onsetCurve, keys []KeySpan, t1 float64) []Section {
	const half = 12 // 6 s
	f := features(c, o)
	whole := []Section{{T0: round(c.T0, 2), T1: round(t1, 2), Label: "A", Key: keyOf(keys, c.T0, t1)}}
	if len(f) < 3*half {
		return whole
	}
	m := similarity(f)
	novelty := make([]float64, len(f))
	for i := half; i <= len(f)-half; i++ {
		s := 0.0
		for a := -half; a < half; a++ {
			for b := -half; b < half; b++ {
				w := math.Exp(-float64(a*a+b*b) / (half * half / 2))
				if (a < 0) != (b < 0) {
					w = -w
				}
				s += w * m[i+a][i+b]
			}
		}
		novelty[i] = s
	}
	mean, dev := 0.0, 0.0
	for _, v := range novelty {
		mean += v / float64(len(f))
	}
	for _, v := range novelty {
		dev += (v - mean) * (v - mean) / float64(len(f))
	}
	cuts := []int{0}
	for i := half; i <= len(f)-half; i++ {
		a, b := max(0, i-half), min(len(f), i+half+1)
		// The sum of positive weights is near 56: weak changes are ignored.
		if novelty[i] > max(mean+math.Sqrt(dev), 12) && novelty[i] == slices.Max(novelty[a:b]) {
			cuts = append(cuts, i)
		}
	}
	for i := 1; i < len(keys); i++ {
		k := int(math.Round((keys[i].T0 - c.T0) / 0.5))
		// The cut replaces novelty nearby, which is the same event.
		cuts = slices.DeleteFunc(cuts, func(v int) bool { return v > 0 && max(v-k, k-v) < half })
		if k > 0 && k < len(f) {
			cuts = append(cuts, k)
		}
	}
	slices.Sort(cuts)
	cuts = append(cuts, len(f))
	out := whole[:0]
	var known [][]float64
	for i := 0; i+1 < len(cuts); i++ {
		v := make([]float64, len(f[0]))
		for _, x := range f[cuts[i]:cuts[i+1]] {
			for k := range v {
				v[k] += x[k] / float64(cuts[i+1]-cuts[i])
			}
		}
		label := -1
		for k, w := range known {
			if s := distance(v, w); s < 0.6 && (label < 0 || s < distance(v, known[label])) {
				label = k
			}
		}
		if label < 0 {
			label = len(known)
			known = append(known, v)
		}
		end := c.T0 + float64(cuts[i+1])*0.5
		if i+2 == len(cuts) {
			end = t1
		}
		name := string(rune('A' + min(label, 25)))
		t0 := c.T0 + float64(cuts[i])*0.5
		key := keyOf(keys, t0, end)
		if k := len(out); k > 0 && out[k-1].Label == name && out[k-1].Key == key { // not a change after all
			out[k-1].T1 = round(end, 2)
			continue
		}
		out = append(out, Section{T0: round(t0, 2), T1: round(end, 2), Label: name, Key: key})
	}
	return out
}

// notes follows the pitch of a single voice with YIN (de Cheveigné and
// Kawahara, 2002). It also tells which moments have a clear pitch.
func notes(ctx context.Context, p *media.PCM, t0, t1 float64) ([]Note, []bool, error) {
	rate := float64(p.Rate)
	hop := p.Rate / 100
	most := int(rate / 55) // the lowest pitch is near A1
	least := max(2, int(rate/2000))
	size := 1
	for size < 3*most {
		size *= 2
	}
	w := size - most // integration window
	count := int((t1 - t0) * rate / float64(hop))
	pitch, level := make([]float64, count), make([]float64, count)
	err := analysis.Parallel(ctx, count, func() func(int) error {
		rd, fft := p.NewReader(), dsp.NewFFT(2*size)
		raw, x := make([]float32, size*p.Channels), make([]float32, size)
		z, y := make([]complex128, 2*size), make([]complex128, 2*size)
		d := make([]float64, most+1)
		return func(i int) error {
			if err := rd.Interleaved(int64(t0*rate)+int64(i*hop)-int64(size/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", x)
			clear(z)
			clear(y)
			sum := make([]float64, size+1)
			for k, v := range x {
				z[k] = complex(float64(v), 0)
				if k < w {
					y[k] = z[k]
				}
				sum[k+1] = sum[k] + float64(v)*float64(v)
			}
			level[i] = dsp.DB(sum[size] / float64(size))
			if level[i] < -60 {
				return nil
			}
			fft.Forward(z)
			fft.Forward(y)
			for k := range z {
				z[k] *= complex(real(y[k]), -imag(y[k]))
			}
			fft.Inverse(z)
			total := 0.0
			d[0] = 1
			for lag := 1; lag <= most; lag++ {
				v := max(0, sum[w]+sum[lag+w]-sum[lag]-2*real(z[lag]))
				total += v
				if d[lag] = 1; total > 0 {
					d[lag] = v * float64(lag) / total
				}
			}
			for lag := least; lag < most; lag++ {
				if d[lag] > 0.15 {
					continue
				}
				for lag+1 < most && d[lag+1] < d[lag] {
					lag++
				}
				s := 0.0
				if q := d[lag-1] - 2*d[lag] + d[lag+1]; q > 0 {
					s = 0.5 * (d[lag-1] - d[lag+1]) / q
				}
				pitch[i] = 69 + 12*math.Log2(rate/(float64(lag)+s)/440)
				break
			}
			return nil
		}
	})
	if err != nil {
		return nil, nil, err
	}
	out, voiced := []Note{}, make([]bool, count)
	sec := float64(hop) / rate
	flush := func(a, b int) {
		if b-a < 6 {
			return
		}
		s := slices.Clone(pitch[a:b])
		slices.Sort(s)
		mid := s[len(s)/2]
		e := 0.0
		for _, l := range level[a:b] {
			e += math.Pow(10, l/10) / float64(b-a)
		}
		n := int(math.Round(mid))
		out = append(out, Note{T0: round(t0+float64(a)*sec, 2), T1: round(t0+float64(b)*sec, 2), MIDI: n, Name: NoteName(n),
			Cents: round(100*(mid-float64(n)), 0), Level: round(dsp.DB(e), 1)})
	}
	start := -1
	for i := 0; i <= count; i++ {
		on := i < count && pitch[i] > 0
		if on {
			voiced[i] = true
		}
		if start >= 0 {
			ref := slices.Clone(pitch[max(start, i-10):i])
			slices.Sort(ref)
			// Three frames in a row decide that the pitch has moved.
			moved := on && i+2 < count
			for k := i; moved && k < i+3; k++ {
				moved = pitch[k] > 0 && math.Abs(pitch[k]-ref[len(ref)/2]) > 0.7
			}
			if !on || moved {
				flush(start, i)
				start = -1
			}
		}
		if on && start < 0 {
			start = i
		}
	}
	return out, voiced, nil
}
