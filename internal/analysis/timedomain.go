package analysis

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/media"
)

type timeResult struct {
	stats    Stats
	findings []Finding
}

type span struct {
	a, b int64 // samples, half open
	n    int
}

// merge joins spans separated by less than gap samples; input is ordered.
func merge(in []span, gap int64) []span {
	var out []span
	for _, s := range in {
		if n := len(out); n > 0 && s.a-out[n-1].b <= gap {
			out[n-1].b = max(out[n-1].b, s.b)
			out[n-1].n += s.n
			continue
		}
		out = append(out, s)
	}
	return out
}

// timeDomain makes one sequential pass over samples. It detects clipping,
// clicks, dropouts, silence, inverted phase, DC offset and channel imbalance.
func timeDomain(ctx context.Context, p *media.PCM, k float64, progress func(float64)) (*timeResult, error) {
	peaks, err := channelPeaks(ctx, p)
	if err != nil {
		return nil, err
	}
	var (
		rate   = float64(p.Rate)
		nyq    = rate / 2
		ch     = p.Channels
		rd     = p.NewReader()
		res    = &timeResult{}
		ms     = max(1, p.Rate/1000)
		sum    = make([]float64, ch)
		sq     = make([]float64, ch)
		cross  float64
		clips  []span
		zeros  []span
		click  = make([]float32, p.Frames/int64(ms)+1) // max |2nd difference| per ms
		level  = make([]float64, p.Frames/int64(ms)+1) // energy per ms
		corr   = make([][3]float64, p.Frames/int64(p.Rate)+1)
		zeroAt = int64(-1)
		prev   = make([][2]float64, ch)
		run    = make([]int64, ch)   // flat run length
		entry  = make([]float64, ch) // slope before the run
		over   = make([]int64, ch)
	)
	flat := func(c int, end int64, exit float64) {
		// A flat top at the peak that was entered or left at speed.
		if run[c] >= 3 && max(entry[c], exit) > 1e-3 {
			clips = append(clips, span{end - run[c], end, 1})
		}
		run[c] = 0
	}

	const block = 1 << 16
	x := make([]float32, block*ch)
	for at := int64(0); at < p.Frames; at += block {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		progress(float64(at) / float64(p.Frames))
		n := min(block, p.Frames-at)
		if err := rd.Interleaved(at, x[:n*int64(ch)]); err != nil {
			return nil, err
		}
		for i := range n {
			pos := at + i
			m := pos / int64(ms)
			quiet := true
			for c := range ch {
				v := float64(x[int(i)*ch+c])
				a := math.Abs(v)
				sum[c] += v
				sq[c] += v * v
				level[m] += v * v / float64(ch)
				if a > 3.1e-5 {
					quiet = false
				}
				d := math.Abs(v - prev[c][0])
				if a >= 0.98*peaks[c] && peaks[c] > 0.05 {
					switch {
					case run[c] == 0:
						run[c], entry[c] = 1, d
					case d < 1e-4:
						run[c]++
					default:
						flat(c, pos, d)
						run[c], entry[c] = 1, d
					}
				} else if run[c] > 0 {
					flat(c, pos, d)
				}
				if a > 1.0001 {
					over[c]++
				} else {
					if over[c] >= 3 {
						clips = append(clips, span{pos - over[c], pos, 1})
					}
					over[c] = 0
				}
				if pos > 1 {
					click[m] = max(click[m], float32(math.Abs(v-2*prev[c][0]+prev[c][1])))
				}
				prev[c][1], prev[c][0] = prev[c][0], v
			}
			if ch == 2 {
				l, r := float64(x[2*i]), float64(x[2*i+1])
				cross += l * r
				s := &corr[pos/int64(p.Rate)]
				s[0] += l * r
				s[1] += l * l
				s[2] += r * r
			}
			if quiet && zeroAt < 0 {
				zeroAt = pos
			} else if !quiet && zeroAt >= 0 {
				if zeroAt > 0 && pos-zeroAt >= int64(5*ms) {
					zeros = append(zeros, span{zeroAt, pos, 1})
				}
				zeroAt = -1
			}
		}
	}
	for c := range ch {
		if over[c] >= 3 {
			clips = append(clips, span{p.Frames - over[c], p.Frames, 1})
		}
		flat(c, p.Frames, 0)
	}

	add := func(kind, title, detail string, sev float64, a, b int64, f0, f1 float64) {
		res.findings = append(res.findings, Finding{Kind: kind, Title: title, Detail: detail,
			Severity: sev, T0: float64(a) / rate, T1: float64(b) / rate, F0: f0, F1: f1})
	}
	// rms over ms blocks [a, b)
	rms := func(a, b int64) float64 {
		a, b = max(a, 0), min(b, int64(len(level)))
		if b <= a {
			return 0
		}
		s := 0.0
		for _, e := range level[a:b] {
			s += e
		}
		return math.Sqrt(s / float64((b-a)*int64(ms)))
	}

	slices.SortFunc(clips, func(a, b span) int { return int(a.a - b.a) })
	for _, s := range merge(clips, int64(p.Rate/2)) {
		if float64(s.n) < k { // a single flat top is reported at default sensitivity
			continue
		}
		add("clipping", "Clipping", fmt.Sprintf("%d flattened or over-range peaks", s.n),
			0.5+math.Log10(float64(s.n))/5, s.a, s.b, 0, nyq)
	}

	var drops []span
	for _, s := range zeros {
		before, after := rms(s.a/int64(ms)-10, s.a/int64(ms)), rms(s.b/int64(ms)+1, s.b/int64(ms)+11)
		if s.b-s.a <= int64(p.Rate) && amp(before) > -50 && amp(after) > -50 {
			drops = append(drops, s)
			add("dropout", "Dropout", fmt.Sprintf("%.0f ms of digital silence inside the signal", 1000*float64(s.b-s.a)/rate),
				0.8, s.a, s.b, 0, nyq)
		}
	}

	for _, i := range impulses(click, k) {
		a := int64(i) * int64(ms)
		if slices.ContainsFunc(drops, func(s span) bool { return a > s.a-int64(8*ms) && a < s.b+int64(8*ms) }) {
			continue
		}
		ratio := clickRatio(click, i)
		add("click", "Click", fmt.Sprintf("Impulse %.0f× above the local sample-to-sample change", ratio),
			0.3+math.Log10(ratio)/4, a, a+int64(ms), 0, nyq)
	}

	// Silence: 10 ms blocks below -70 dBFS for at least a second.
	start := int64(-1)
	blocks := (p.Frames + int64(ms) - 1) / int64(ms)
	for i := int64(0); i <= blocks; i += 10 {
		q := i < blocks && amp(rms(i, min(i+10, blocks))) < -70
		if q && start < 0 {
			start = i
		}
		if (!q || i+10 > blocks) && start >= 0 {
			if i-start >= 1000 {
				add("silence", "Silence", fmt.Sprintf("%.1f s below -70 dBFS", float64(i-start)*float64(ms)/rate),
					0.15, start*int64(ms), min(i*int64(ms), p.Frames), 0, nyq)
			}
			start = -1
		}
	}

	// Inverted polarity between channels.
	var inv []span
	for i, s := range corr {
		if math.Sqrt(s[1]*s[2])/rate > 1e-6 && s[0]/math.Sqrt(s[1]*s[2]) < -0.4*k {
			inv = append(inv, span{int64(i) * int64(p.Rate), min(int64(i+1)*int64(p.Rate), p.Frames), 1})
		}
	}
	for _, s := range merge(inv, 0) {
		if s.b-s.a >= int64(p.Rate)*3/2 {
			add("phase", "Channels out of phase", "Left and right are negatively correlated; a mono mix cancels",
				0.6, s.a, s.b, 0, nyq)
		}
	}

	st := &res.stats
	n, energy := float64(max(p.Frames, 1)), 0.0
	for c := range ch {
		st.DC = append(st.DC, sum[c]/n)
		energy += sq[c] / n / float64(ch)
	}
	st.Peak, st.RMS = amp(slices.Max(peaks)), amp(math.Sqrt(energy))
	st.Crest = st.Peak - st.RMS
	if ch == 2 {
		st.Balance = amp(math.Sqrt(sq[0]/n)) - amp(math.Sqrt(sq[1]/n))
		if d := math.Sqrt(sq[0] * sq[1]); d > 0 {
			st.Corr = cross / d
		}
		if math.Abs(st.Balance) > 6*k {
			side := "right"
			if st.Balance < 0 {
				side = "left"
			}
			add("balance", "Channel imbalance", fmt.Sprintf("The %s channel is %.1f dB quieter", side, math.Abs(st.Balance)),
				0.4, 0, p.Frames, 0, nyq)
		}
	}
	for c, dc := range st.DC {
		if math.Abs(dc) > 0.005*k {
			add("dc", "DC offset", fmt.Sprintf("Channel %d is shifted by %+.2f %% of full scale", c+1, 100*dc),
				0.4, 0, p.Frames, 0, 20)
		}
	}
	return res, nil
}

func channelPeaks(ctx context.Context, p *media.PCM) ([]float64, error) {
	const block = 1 << 18
	n := int((p.Frames + block - 1) / block)
	part := make([][]float64, n)
	err := parallel(ctx, n, func() func(int) error {
		rd, x := p.NewReader(), make([]float32, block*p.Channels)
		return func(i int) error {
			part[i] = make([]float64, p.Channels)
			if err := rd.Interleaved(int64(i)*block, x); err != nil {
				return err
			}
			for j, v := range x {
				c := j % p.Channels
				part[i][c] = max(part[i][c], math.Abs(float64(v)))
			}
			return nil
		}
	})
	out := make([]float64, p.Channels)
	for _, x := range part {
		for c := range x {
			out[c] = max(out[c], x[c])
		}
	}
	return out, err
}

func clickRatio(d []float32, i int) float64 {
	w := slices.Clone(d[max(0, i-50):min(len(d), i+51)])
	slices.Sort(w)
	return float64(d[i]) / max(float64(w[len(w)/2]), 1e-4)
}

// impulses finds isolated outliers in the sample-to-sample curvature: a click
// lasts a few ms and dies at once, unlike a musical attack that rings.
func impulses(d []float32, k float64) []int {
	var out []int
	for i := 10; i < len(d)-10; i++ {
		v := float64(d[i])
		if v < 0.01*k || (len(out) > 0 && i-out[len(out)-1] < 10) {
			continue
		}
		if d[i] < slices.Max(d[i-2:i+3]) {
			continue
		}
		around := max(slices.Max(d[i-8:i-2]), slices.Max(d[i+3:i+9]))
		if float64(around) < v/(4*k) && clickRatio(d, i) > 10*k {
			out = append(out, i)
		}
	}
	return out
}
