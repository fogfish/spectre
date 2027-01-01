package restore

import (
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
)

// dehum subtracts sinusoids at harmonics of the tracked mains frequency. They
// are fitted in Hann weighted segments of 1 s every 0.25 s.
func dehum(j *job) (string, error) {
	track, err := analysis.Mains(j.ctx, j.in, j.e.Hz)
	if err != nil {
		return "", err
	}
	rate, ch := j.in.Rate, j.in.Channels
	hop := max(1, rate/4)
	n := 4 * hop
	win := dsp.Window("hann", n)
	count := int((j.in.Frames+int64(n))/int64(hop)) + 1
	start := func(i int) int64 { return int64(i)*int64(hop) - int64(n-hop) }
	freq := func(i int) float64 { return track.At(float64(start(i)+int64(n/2)) / float64(rate)) }
	most := int(min(20, 0.45*float64(rate)/track.Nominal))

	// amp[i][c*most+h] is the complex amplitude at the start of a segment; ref
	// is the same between harmonics, where only programme and noise exist.
	amp, ref := make([][]complex128, count), make([][]float64, count)
	err = analysis.Parallel(j.ctx, count, func() func(int) error {
		rd, raw := j.in.NewReader(), make([]float32, n*ch)
		return func(i int) error {
			if err := rd.Interleaved(start(i), raw); err != nil {
				return err
			}
			amp[i], ref[i] = make([]complex128, ch*most), make([]float64, ch*most)
			// Segments at the borders are fitted to the samples that exist.
			weight := 0.0
			for s, w := range win {
				if at := start(i) + int64(s); at >= 0 && at < j.in.Frames {
					weight += w
				}
			}
			if weight < float64(n)/16 {
				return nil
			}
			for h := range most {
				f := freq(i) * float64(h+1)
				r1, r2 := cmplx.Conj(rotor(f, rate)), cmplx.Conj(rotor(f+7, rate))
				o1, o2 := complex(1, 0), complex(1, 0)
				var s1, s2 [2]complex128
				for s, w := range win {
					for c := range ch {
						v := complex(w*float64(raw[s*ch+c]), 0)
						s1[c] += v * o1
						s2[c] += v * o2
					}
					o1 *= r1
					o2 *= r2
				}
				for c := range ch {
					// Half of a real sine is at the negative frequency.
					amp[i][c*most+h] = s1[c] * complex(2/weight, 0)
					ref[i][c*most+h] = cmplx.Abs(s2[c]) * 2 / weight
				}
			}
			return nil
		}
	})
	if err != nil {
		return "", err
	}
	quantile := func(q float64, f func(i int) float64) float64 {
		v := make([]float64, count)
		for i := range v {
			v[i] = f(i)
		}
		slices.Sort(v)
		return v[int(q*float64(count))]
	}
	limit, lines := make([]float64, ch*most), map[int]bool{} // harmonics
	for k := range limit {
		level := func(i int) float64 { return cmplx.Abs(amp[i][k]) }
		a := quantile(0.5, level)
		// Hum is there all the time, notes near a harmonic come and go.
		steady := quantile(0.2, level) > 0.5*a
		if steady && a > 2*quantile(0.5, func(i int) float64 { return ref[i][k] }) && a > 1e-6 {
			limit[k] = 1.5 * a
			lines[k%most] = true
		}
	}
	if len(lines) == 0 {
		return fmt.Sprintf("no steady hum near %.0f Hz, nothing changed", track.Nominal), j.stream(func(int64, []float32) {})
	}

	acc := make([]float64, n*ch)
	rd, out := j.in.NewReader(), make([]float32, hop*ch)
	for i := range count {
		if err := j.ctx.Err(); err != nil {
			return "", err
		}
		for k, top := range limit {
			a := amp[i][k]
			if top == 0 || a == 0 {
				continue
			}
			if m := cmplx.Abs(a); m > top {
				a *= complex(top/m, 0)
			}
			c, step := k/most, rotor(freq(i)*float64(k%most+1), rate)
			for s, w := range win {
				acc[s*ch+c] += w / 2 * real(a) // Hann windows add up to 2
				a *= step
			}
		}
		if at := start(i); at >= 0 && at < j.in.Frames {
			if err := rd.Interleaved(at, out); err != nil {
				return "", err
			}
			for s := range out {
				if t := float64(at+int64(s/ch)) / float64(rate); t >= j.e.T0 && t < j.e.T1 {
					out[s] -= float32(acc[s])
				}
			}
			if err := j.out.Write(out[:min(int64(hop), j.in.Frames-at)*int64(ch)]); err != nil {
				return "", err
			}
			j.progress(float64(at) / float64(j.in.Frames))
		}
		copy(acc, acc[hop*ch:])
		clear(acc[(n-hop)*ch:])
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range track.Points {
		lo, hi = min(lo, p.Hz), max(hi, p.Hz)
	}
	return fmt.Sprintf("%d lines of hum subtracted, mains frequency %.2f to %.2f Hz", len(lines), lo, hi), nil
}
