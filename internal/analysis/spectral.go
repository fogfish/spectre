package analysis

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Hz formats a frequency for people.
func Hz(f float64) string {
	if f >= 1000 {
		return fmt.Sprintf("%.2f kHz", f/1000)
	}
	return fmt.Sprintf("%.0f Hz", f)
}

// fftSize is the power of two nearest to the requested duration.
func fftSize(rate int, seconds float64) int {
	return 1 << max(6, int(math.Round(math.Log2(float64(rate)*seconds))))
}

func median(x []float64) float64 {
	if len(x) == 0 {
		return -200
	}
	s := slices.Clone(x)
	slices.Sort(s)
	return s[len(s)/2]
}

// histogram of levels: 0.5 dB steps from -140 dB.
type histogram [300]uint32

func levelIndex(db float64) int { return max(0, min(299, int((db+140)*2))) }

func (h *histogram) quantile(q float64, total int) float64 {
	need, seen := q*float64(total), 0.0
	for i, n := range h {
		if seen += float64(n); seen > need {
			return float64(i)/2 - 140
		}
	}
	return 10
}

// longTerm studies statistics of the whole recording with fine frequency
// resolution: steady tones, mains hum and a sharp band limit.
func longTerm(ctx context.Context, p *media.PCM, k float64) ([]Finding, error) {
	n := fftSize(p.Rate, 0.34)
	for n > 1024 && p.Frames/int64(n/2) < 12 {
		n /= 2
	}
	frames := int(p.Frames / int64(n/2))
	if frames < 12 {
		return nil, nil
	}
	bins, hz := n/2+1, float64(p.Rate)/float64(n)
	type acc struct {
		hist   []histogram
		mean   []float64
		frames int
	}
	var (
		mu   sync.Mutex
		accs []*acc
	)
	err := Parallel(ctx, frames, func() func(int) error {
		a := &acc{hist: make([]histogram, bins), mean: make([]float64, bins)}
		mu.Lock()
		accs = append(accs, a)
		mu.Unlock()
		sp, rd := dsp.NewSpectrum(n, "blackman-harris"), p.NewReader()
		raw, mono, pow := make([]float32, n*p.Channels), make([]float32, n), make([]float64, bins)
		return func(i int) error {
			if err := rd.Interleaved(int64(i)*int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			sp.Power(mono, pow)
			total := 0.0
			for _, x := range pow {
				total += x
			}
			if dsp.DB(total) < -75 { // silence says nothing about the spectrum
				return nil
			}
			a.frames++
			for b, x := range pow {
				a.hist[b][levelIndex(dsp.DB(x))]++
				a.mean[b] += x
			}
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	sum := &acc{hist: make([]histogram, bins), mean: make([]float64, bins)}
	for _, a := range accs {
		sum.frames += a.frames
		for b := range bins {
			sum.mean[b] += a.mean[b]
			for i, c := range a.hist[b] {
				sum.hist[b][i] += c
			}
		}
	}
	if sum.frames < 8 {
		return nil, nil
	}
	low, high, mean := make([]float64, bins), make([]float64, bins), make([]float64, bins)
	for b := range bins {
		low[b] = sum.hist[b].quantile(0.2, sum.frames)
		high[b] = sum.hist[b].quantile(0.8, sum.frames)
		mean[b] = dsp.DB(sum.mean[b] / float64(sum.frames))
	}

	dur := p.Duration()
	out := tones(low, high, hz, dur, k)
	return append(out, bandLimit(mean, hz, dur)...), nil
}

type tone struct{ f, level, above float64 }

// tones finds narrow lines present at least 80 % of the time.
func tones(low, high []float64, hz, dur, k float64) []Finding {
	var found []tone
	for b := max(3, int(20/hz)); b < len(low)-4; b++ {
		if low[b] < -95 || low[b] < low[b-1] || low[b] <= low[b+1] || high[b]-low[b] > 12 {
			continue
		}
		around := append(slices.Clone(low[max(1, b-24):max(1, b-4)]), low[min(len(low), b+5):min(len(low), b+25)]...)
		above := low[b] - median(around)
		if above < 15*k {
			continue
		}
		// Parabolic interpolation refines the frequency below bin width.
		l, c, r := low[b-1], low[b], low[b+1]
		d := 0.0
		if q := l - 2*c + r; q < 0 {
			d = 0.5 * (l - r) / q
		}
		t := tone{(float64(b) + d) * hz, low[b], above}
		if n := len(found); n > 0 && t.f-found[n-1].f < 6*hz {
			if t.level > found[n-1].level {
				found[n-1] = t
			}
			continue
		}
		found = append(found, t)
	}

	var out []Finding
	for _, mains := range []float64{50, 60} {
		var hum []tone
		rest := found[:0:0]
		for _, t := range found {
			h := math.Round(t.f / mains)
			if h >= 1 && h <= 10 && math.Abs(t.f-h*mains) < max(1.2, hz/2) {
				hum = append(hum, t)
			} else {
				rest = append(rest, t)
			}
		}
		// One line may be a coincidence unless it is the fundamental or its
		// rectified double.
		if len(hum) == 0 || hum[0].f > 2.1*mains {
			continue
		}
		found = rest
		best := slices.MaxFunc(hum, func(a, b tone) int { return int(1000 * (a.level - b.level)) })
		out = append(out, Finding{Kind: "hum", Title: fmt.Sprintf("Mains hum %.0f Hz", mains),
			Detail:   fmt.Sprintf("%d harmonic line(s), the strongest is %s at %.0f dBFS", len(hum), Hz(best.f), best.level),
			Severity: 0.4 + best.above/100, T1: dur,
			F0: hum[0].f - 3*hz, F1: hum[len(hum)-1].f + 3*hz})
	}
	for _, t := range found {
		out = append(out, Finding{Kind: "tone", Title: "Steady tone " + Hz(t.f),
			Detail:   fmt.Sprintf("%.0f dBFS, %.0f dB above its surroundings during most of the recording", t.level, t.above),
			Severity: 0.2 + t.above/100, T1: dur, F0: t.f - 3*hz, F1: t.f + 3*hz})
	}
	return out
}

// bandLimit finds a cliff in the average spectrum above which nothing exists.
func bandLimit(mean []float64, hz, dur float64) []Finding {
	w := max(2, int(400/hz))
	nyq := float64(len(mean)-1) * hz
	avg := func(a, b int) float64 { return median(mean[max(0, a):min(len(mean), b)]) }
	best, at := 0.0, 0
	for b := int(3000 / hz); b < int(0.95*nyq/hz)-w; b += max(1, w/8) {
		if d := avg(b-w, b) - avg(b+w/2, b+w/2+w); d > best {
			best, at = d, b
		}
	}
	if at == 0 || best < 20 {
		return nil
	}
	floor := avg(at+w/2, at+w/2+w)
	for b := at + w; b+w < len(mean); b += w {
		if avg(b, b+w) > floor+10 {
			return nil
		}
	}
	f := (float64(at) + float64(w)/4) * hz
	return []Finding{{Kind: "bandlimit", Title: "Band limit near " + Hz(f),
		Detail:   fmt.Sprintf("Level falls by %.0f dB and stays there; typical of lossy encoding or resampling", best),
		Severity: 0.25, T1: dur, F0: f, F1: nyq}}
}

// events finds energy that is unusual for its band: louder than the 90th
// percentile of the surrounding minute by a margin. Neighbouring cells are
// joined into one time-frequency box.
func events(ctx context.Context, p *media.PCM, k float64) ([]Finding, error) {
	n := fftSize(p.Rate, 0.043)
	hop := n / 2
	frames := int(p.Frames / int64(hop))
	if frames < 20 {
		return nil, nil
	}
	hz, dt := float64(p.Rate)/float64(n), float64(hop)/float64(p.Rate)

	// Third octave bands; low bands narrower than a bin are skipped.
	type band struct{ a, b int }
	var bands []band
	for f, prev := 25.0, 1; f < float64(p.Rate)/2; f *= math.Pow(2, 1.0/3) {
		if e := min(n/2+1, int(math.Round(f*math.Pow(2, 1.0/6)/hz))); e > prev {
			bands = append(bands, band{prev, e})
			prev = e
		}
	}
	nb := len(bands)
	pow := make([]float32, frames*nb)
	const chunk = 64
	err := Parallel(ctx, (frames+chunk-1)/chunk, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, "hann"), p.NewReader()
		raw, mono, x := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1)
		return func(c int) error {
			for t := c * chunk; t < min(frames, (c+1)*chunk); t++ {
				if err := rd.Interleaved(int64(t)*int64(hop)-int64(hop/2), raw); err != nil {
					return err
				}
				media.Mix(raw, p.Channels, "mix", mono)
				sp.Power(mono, x)
				for i, b := range bands {
					s := 0.0
					for _, v := range x[b.a:b.b] {
						s += v
					}
					pow[t*nb+i] = float32(s)
				}
			}
			return nil
		}
	})
	if err != nil {
		return nil, err
	}

	excess := make([]float32, frames*nb) // dB above the threshold
	err = Parallel(ctx, nb, func() func(int) error {
		return func(b int) error { score(pow, excess, frames, nb, b, int(60/dt), k); return nil }
	})
	if err != nil {
		return nil, err
	}

	var found []blob
	const gap = 4 // frames bridged inside one event
	stack := []int{}
	for i := range excess {
		if excess[i] <= 0 {
			continue
		}
		t0, t1, b0, b1, cells, top := frames, 0, nb, 0, 0, float32(0)
		stack = append(stack[:0], i)
		top, excess[i] = excess[i], 0
		for len(stack) > 0 {
			c := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			t, b := c/nb, c%nb
			t0, t1, b0, b1 = min(t0, t), max(t1, t), min(b0, b), max(b1, b)
			cells++
			for tt := max(0, t-gap); tt <= min(frames-1, t+gap); tt++ {
				for bb := max(0, b-1); bb <= min(nb-1, b+1); bb++ {
					if j := tt*nb + bb; excess[j] > 0 {
						top, excess[j] = max(top, excess[j]), 0
						stack = append(stack, j)
					}
				}
			}
		}
		if cells < 3 {
			continue
		}
		found = append(found, blob{t0, t1, b0, b1, float64(top)})
	}

	var out []Finding
	for _, e := range unique(found, int(30/dt), k) {
		f0, f1 := float64(bands[e.b0].a)*hz, float64(bands[e.b1].b)*hz
		kind, title := "event", "Unusual sound"
		if float64(e.b1-e.b0+1) >= 0.6*float64(nb) {
			kind, title = "burst", "Broadband burst"
		}
		over := e.top + 8*k
		out = append(out, Finding{Kind: kind, Title: title,
			Detail:   fmt.Sprintf("%s to %s, %.0f dB above the loud parts around it", Hz(f0), Hz(f1), over),
			Severity: 0.2 + over/50,
			T0:       max(0, float64(e.t0)*dt), T1: min(p.Duration(), float64(e.t1+1)*dt), F0: f0, F1: f1})
	}
	return out, nil
}

// blob is a connected group of loud cells: frames, bands and peak excess.
type blob struct {
	t0, t1, b0, b1 int
	top            float64
}

// unique drops blobs that recur: a drum hit or a syllable is loud against the
// background, but has peers of similar strength in close bands nearby. An
// octave of slack covers formants and notes, which move between bands.
func unique(in []blob, reach int, k float64) []blob {
	const slack = 3
	slices.SortFunc(in, func(a, b blob) int { return a.t0 - b.t0 })
	var out []blob
	first := 0
	for i, e := range in {
		for in[first].t0 < e.t0-reach {
			first++
		}
		peers := 0
		for j := first; j < len(in) && in[j].t0 <= e.t0+reach; j++ {
			if o := in[j]; j != i && o.b0 <= e.b1+slack && o.b1 >= e.b0-slack && o.top >= e.top-6*k {
				peers++
			}
		}
		if float64(peers) < 2/k {
			out = append(out, e)
		}
	}
	return out
}

// score writes how far band b exceeds its local threshold, in dB.
func score(pow, excess []float32, frames, nb, b, window int, k float64) {
	db := make([]float64, frames)
	for t := range db {
		// Averaging three frames tames the variance of noise.
		s, n := 0.0, 0.0
		for j := max(0, t-1); j <= min(frames-1, t+1); j++ {
			s += float64(pow[j*nb+b])
			n++
		}
		db[t] = dsp.DB(s / n)
	}
	var h histogram
	window = min(window, frames)
	lo, hi := 0, window
	for _, v := range db[:hi] {
		h[levelIndex(v)]++
	}
	loud, mid := 0.0, 0.0
	for t := range db {
		for hi < frames && hi < t+window/2 {
			h[levelIndex(db[hi])]++
			h[levelIndex(db[lo])]--
			hi++
			lo++
		}
		if t%8 == 0 {
			loud, mid = h.quantile(0.9, window), h.quantile(0.5, window)
		}
		if v := db[t]; v > -75 {
			excess[t*nb+b] = float32(max(0, min(v-loud-8*k, v-mid-12*k)))
		}
	}
}
