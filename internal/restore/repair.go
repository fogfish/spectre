package restore

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
)

// gap is a run of samples [a, b) in one channel to be replaced.
type gap struct {
	ch   int
	a, b int64
	fix  []float32
}

const wing = 2048 // samples on each side that define the model

// interpolate fills gaps in place. Groups of close gaps are solved together.
// keep, if set, decides whether a restored value is acceptable.
func (j *job) interpolate(gaps []gap, order int, keep func(old, new float64) float64) error {
	rd := j.in.NewReader()
	for i := 0; i < len(gaps); {
		k := i + 1
		for k < len(gaps) && gaps[k].ch == gaps[i].ch && gaps[k].a-gaps[k-1].b < wing/2 && gaps[k].b-gaps[i].a < 3*wing {
			k++
		}
		if err := j.ctx.Err(); err != nil {
			return err
		}
		j.progress(0.5 * float64(i) / float64(len(gaps)))
		group := gaps[i:k]
		from := group[0].a - wing
		raw := make([]float32, int(group[len(group)-1].b+wing-from)*j.in.Channels)
		if err := rd.Interleaved(from, raw); err != nil {
			return err
		}
		x := make([]float64, len(raw)/j.in.Channels)
		for s := range x {
			x[s] = float64(raw[s*j.in.Channels+group[0].ch])
		}
		// Outside of the recording is no signal to learn from.
		known := [][]float64{}
		start := int(max(0, -from))
		stop := int(min(int64(len(x)), j.in.Frames-from))
		var missing []int
		usable := 0
		for g := range group {
			a, b := int(group[g].a-from), int(group[g].b-from)
			if a-start > 3*order {
				known = append(known, x[start:a])
				usable += a - start
			}
			start = b
			for s := a; s < b; s++ {
				missing = append(missing, s)
			}
		}
		if stop-start > 3*order {
			known = append(known, x[start:stop])
			usable += stop - start
		}
		old := slices.Clone(x)
		if usable > 6*order {
			dsp.Interpolate(x, missing, dsp.Burg(known, order))
		} else {
			// Too little clean signal: alternate between model and samples.
			for range 5 {
				if !dsp.Interpolate(x, missing, dsp.Burg([][]float64{x}, order)) {
					break
				}
			}
		}
		for g := range group {
			for s := group[g].a; s < group[g].b; s++ {
				v := keep(old[s-from], x[s-from])
				if math.IsNaN(v) || math.IsInf(v, 0) {
					v = old[s-from]
				}
				group[g].fix = append(group[g].fix, float32(v))
			}
		}
		i = k
	}
	return nil
}

// patch writes the recording with the gaps replaced; all else is bit-exact.
func (j *job) patch(gaps []gap) error {
	slices.SortFunc(gaps, func(a, b gap) int { return cmp.Compare(a.a, b.a) })
	first := 0
	return j.stream(func(at int64, x []float32) {
		end := at + int64(len(x)/j.in.Channels)
		for i := first; i < len(gaps) && gaps[i].a < end; i++ {
			g := gaps[i]
			for s := max(g.a, at); s < min(g.b, end); s++ {
				x[int(s-at)*j.in.Channels+g.ch] = g.fix[s-g.a]
			}
		}
		for first < len(gaps) && gaps[first].b <= end && gaps[first].a < end {
			first++
		}
	})
}

// defects runs the detectors of the report inside of the edited time range.
func (j *job) defects(kind string) ([]analysis.Finding, error) {
	all, err := analysis.Defects(j.ctx, j.in, j.e.strength())
	return slices.DeleteFunc(all, func(f analysis.Finding) bool {
		return f.Kind != kind || f.T1 < j.e.T0 || f.T0 > j.e.T1
	}), err
}

func (j *job) sample(t float64) int64 { return int64(math.Round(t * float64(j.in.Rate))) }

func declick(j *job) (string, error) {
	found, err := j.defects("click")
	if err != nil {
		return "", err
	}
	const order = 32
	ms := int64(max(1, j.in.Rate/1000))
	rd, ch := j.in.NewReader(), j.in.Channels
	var gaps []gap
	for c := range ch {
		for _, f := range found {
			a, b := j.sample(f.T0)-3*ms, j.sample(f.T1)+3*ms
			from := a - wing
			raw := make([]float32, int(b+wing-from)*ch)
			if err := rd.Interleaved(from, raw); err != nil {
				return "", err
			}
			x := make([]float64, len(raw)/ch)
			for i := range x {
				x[i] = float64(raw[i*ch+c])
			}
			lo, hi, ok := extent(x, int(a-from), int(b-from), order)
			if !ok {
				continue
			}
			g := gap{ch: c, a: max(0, from+int64(lo)), b: min(j.in.Frames, from+int64(hi))}
			if n := len(gaps); n > 0 && gaps[n-1].ch == c && g.a <= gaps[n-1].b {
				gaps[n-1].b = max(gaps[n-1].b, g.b)
				continue
			}
			if g.b > g.a {
				gaps = append(gaps, g)
			}
		}
	}
	if err := j.interpolate(gaps, 64, func(_, v float64) float64 { return v }); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d of %d clicks repaired", countTimes(gaps, 5*ms), len(found)), j.patch(gaps)
}

// countTimes counts gaps once if they hit several channels at the same time.
func countTimes(gaps []gap, near int64) int {
	at := []int64{}
	for _, g := range gaps {
		at = append(at, g.a)
	}
	slices.Sort(at)
	n := 0
	for i, a := range at {
		if i == 0 || a-at[i-1] > near {
			n++
		}
	}
	return n
}

// extent finds the samples in x[a:b] that the surroundings do not predict.
// Prediction errors start at the first bad sample forwards, and at the last one
// backwards.
func extent(x []float64, a, b, order int) (int, int, bool) {
	m := dsp.Burg([][]float64{x[:a], x[b:]}, order)
	residual := func(i, dir int) float64 {
		s := 0.0
		for k, v := range m {
			if q := i - dir*k; q >= 0 && q < len(x) {
				s += v * x[q]
			}
		}
		return math.Abs(s)
	}
	sum, n := 0.0, 0
	for i := order; i < len(x); i++ {
		if i < a || i >= b+order {
			r := residual(i, 1)
			sum += r * r
			n++
		}
	}
	limit := max(5*math.Sqrt(sum/float64(max(n, 1))), 1e-4)
	lo, hi := b, a
	for i := a; i < b; i++ {
		if residual(i, 1) > limit {
			lo = i
			break
		}
	}
	for i := b - 1; i >= a; i-- {
		if residual(i, -1) > limit {
			hi = i + 1
			break
		}
	}
	return lo - 1, hi + 1, hi > lo
}

func declip(j *job) (string, error) {
	found, err := j.defects("clipping")
	if err != nil {
		return "", err
	}
	ch, rd := j.in.Channels, j.in.NewReader()
	var gaps []gap
	const block = 1 << 16
	for c := range ch {
		for _, f := range found {
			a, b := max(0, j.sample(f.T0)), min(j.in.Frames, j.sample(f.T1)+1)
			scan := func(f func(at int64, v float64)) error {
				raw := make([]float32, block*ch)
				for at := a; at < b; at += block {
					x := raw[:min(block, b-at)*int64(ch)]
					if err := rd.Interleaved(at, x); err != nil {
						return err
					}
					for i := c; i < len(x); i += ch {
						f(at+int64(i/ch), float64(x[i]))
					}
				}
				return j.ctx.Err()
			}
			peak := 0.0
			if err := scan(func(_ int64, v float64) { peak = max(peak, math.Abs(v)) }); err != nil {
				return "", err
			}
			// Over-range samples of float sources are intact.
			if peak < 0.05 || peak > 1.0001 {
				continue
			}
			run, sign := gap{ch: c, a: -1}, false
			end := func(at int64) {
				if run.a >= 0 && at-run.a >= 2 {
					gaps = append(gaps, gap{ch: c, a: run.a, b: at})
				}
				run.a = -1
			}
			err := scan(func(at int64, v float64) {
				hot := math.Abs(v) >= 0.98*peak
				if !hot || (run.a >= 0 && (v > 0) != sign) {
					end(at)
				}
				if hot && run.a < 0 {
					run.a, sign = at, v > 0
				}
			})
			if err != nil {
				return "", err
			}
			end(b)
		}
	}
	top := 0.0
	err = j.interpolate(gaps, 32, func(old, v float64) float64 {
		// The true peak was not lower, and hardly more than twice as high.
		if v*old <= 0 || math.Abs(v) < math.Abs(old) {
			v = old
		}
		v = max(-2*math.Abs(old), min(2*math.Abs(old), v))
		top = max(top, math.Abs(v))
		return v
	})
	if err != nil {
		return "", err
	}
	res := fmt.Sprintf("%d peaks restored in %d places", len(gaps), len(found))
	if top > 1 {
		res += fmt.Sprintf(", the highest reaches %+.1f dBFS: lower the level before playback", db(top*top))
	}
	return res, j.patch(gaps)
}

func fill(j *job) (string, error) {
	found, err := j.defects("dropout")
	if err != nil {
		return "", err
	}
	var gaps []gap
	long := 0
	for c := range j.in.Channels {
		for _, f := range found {
			if f.T1-f.T0 > 0.05 {
				if c == 0 {
					long++
				}
				continue
			}
			gaps = append(gaps, gap{ch: c, a: j.sample(f.T0), b: j.sample(f.T1)})
		}
	}
	if err := j.interpolate(gaps, 128, func(_, v float64) float64 { return v }); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d dropouts filled, %d are longer than 50 ms and left alone", len(gaps)/j.in.Channels, long), j.patch(gaps)
}

// level evens out the loudness: quiet passages are raised towards the target,
// background noise below them is not raised further, peaks are limited.
func level(j *job) (string, error) {
	rate, ch := j.in.Rate, j.in.Channels
	size := int64(max(1, rate/100))
	blocks := int(j.in.Frames/size) + 1
	pow, peak := make([]float64, blocks), make([]float64, blocks)
	rd, raw := j.in.NewReader(), make([]float32, size*int64(ch))
	for b := range blocks {
		if b&1023 == 0 {
			if err := j.ctx.Err(); err != nil {
				return "", err
			}
		}
		if err := rd.Interleaved(int64(b)*size, raw); err != nil {
			return "", err
		}
		for _, v := range raw {
			pow[b] += float64(v) * float64(v) / float64(len(raw))
			peak[b] = max(peak[b], math.Abs(float64(v)))
		}
	}
	// 0.4 s loudness, then the gain smoothed over 0.6 s without delay.
	lv := smooth(pow, 20)
	sorted := slices.Clone(lv)
	slices.Sort(sorted)
	floor := db(sorted[len(sorted)/10]) + 3
	g := make([]float64, blocks)
	for b, p := range lv {
		g[b] = max(-20, min(40, j.e.Target-max(db(p), floor, -70)))
	}
	g = smooth(g, 30)
	const ceiling = 0.89 // -1 dBFS
	most := math.Inf(-1)
	for b := range g {
		most = max(most, g[b])
		v := math.Pow(10, g[b]/20)
		if p := max(peak[max(0, b-1)], peak[b], peak[min(blocks-1, b+1)]); p*v > ceiling {
			v = ceiling / p
		}
		g[b] = v
	}
	err := j.stream(func(at int64, x []float32) {
		for i := range x {
			s := at + int64(i/ch)
			if t := float64(s) / float64(rate); t < j.e.T0 || t >= j.e.T1 {
				continue
			}
			pos := max(0, float64(s)/float64(size)-0.5)
			b := int(pos)
			u := pos - float64(b)
			x[i] = float32(float64(x[i]) * (g[b]*(1-u) + g[min(b+1, blocks-1)]*u))
		}
	})
	return fmt.Sprintf("quiet passages raised by up to %.1f dB towards %.0f dBFS", most, j.e.Target), err
}

// smooth is a moving average over 2w+1 values.
func smooth(x []float64, w int) []float64 {
	sum := make([]float64, len(x)+1)
	for i, v := range x {
		sum[i+1] = sum[i] + v
	}
	out := make([]float64, len(x))
	for i := range x {
		a, b := max(0, i-w), min(len(x), i+w+1)
		out[i] = (sum[b] - sum[a]) / float64(b-a)
	}
	return out
}
