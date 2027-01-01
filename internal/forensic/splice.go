// Package forensic looks for traces of editing and lossy coding. Every check
// gives a reason that a person can verify; none of them proves authenticity.
package forensic

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"
	"slices"
	"strings"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Report of all checks.
type Report struct {
	Codec    *Codec             `json:"codec"`
	Findings []analysis.Finding `json:"findings"`
	// Notes tell what every check could see, and what it could not.
	Notes []string `json:"notes"`
}

const most = 50 // findings per check

// Examine runs all checks. declared is the codec of the imported file.
func Examine(ctx context.Context, p *media.PCM, declared string) (*Report, error) {
	r := &Report{Findings: []analysis.Finding{}}
	note := func(format string, a ...any) { r.Notes = append(r.Notes, fmt.Sprintf(format, a...)) }
	lv, err := levels(ctx, p)
	if err != nil {
		return nil, err
	}

	t, err := findCodec(ctx, p, lv)
	if err != nil {
		return nil, err
	}
	if t == nil {
		note("Coding: no traces of MP3, AAC or Vorbis. Resampling and very high bit rates hide them; Opus, AC-3 and others are not checked.")
	} else {
		c := &Codec{Name: t.tr.name, Gain: math.Round(1e4*t.gain) / 1e4, Offset: t.offset}
		c.Expected = strings.HasPrefix(strings.ToLower(declared), strings.ToLower(c.Name))
		r.Codec = c
		sev, why := 0.5, fmt.Sprintf("the file is %s, so it was coded before", declared)
		if c.Expected {
			sev, why = 0.1, "as expected for this file"
		} else if declared == "" {
			why = "the audio was coded before"
		}
		r.Findings = append(r.Findings, analysis.Finding{Kind: "codec", Title: "Traces of " + c.Name + " coding",
			Detail:   fmt.Sprintf("%.1f %% more coefficients vanish at one frame position than at all others; %s", 100*c.Gain, why),
			Severity: sev, T1: p.Duration(), F1: float64(p.Rate) / 2})
		f, err := gridShifts(ctx, p, t, lv, func(float64) {})
		if err != nil {
			return nil, err
		}
		r.Findings = append(r.Findings, f[:min(most, len(f))]...)
		note("Coding: %s frames followed through the recording, %d shifts. A cut by a multiple of %d samples is invisible.", c.Name, len(f), t.tr.hop)
	}

	f, text, err := mainsJumps(ctx, p)
	if err != nil {
		return nil, err
	}
	r.Findings = append(r.Findings, f[:min(most, len(f))]...)
	note("Mains: %s", text)

	if f, err = copies(ctx, p); err != nil {
		return nil, err
	}
	r.Findings = append(r.Findings, f...)
	note("Copies: %d passages of 0.1 s or more repeat sample by sample. Copies that were coded or changed in level afterwards are not found.", len(f))

	if f, err = backgroundSteps(ctx, p); err != nil {
		return nil, err
	}
	r.Findings = append(r.Findings, f[:min(most, len(f))]...)
	note("Background: %d abrupt changes of the quietest level. They also have natural causes, and a new part of a song is one.", len(f))
	note("Nothing found does not prove that a recording is genuine.")

	slices.SortStableFunc(r.Findings, func(a, b analysis.Finding) int {
		if a.T0 < b.T0 {
			return -1
		}
		return 1
	})
	for i := range r.Findings {
		r.Findings[i].ID = i + 1
	}
	return r, nil
}

func wrap(a float64) float64 { return math.Remainder(a, 2*math.Pi) }

func median(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := slices.Clone(x)
	slices.Sort(s)
	return s[len(s)/2]
}

// mainsJumps compares the phase of hum extrapolated from the 2 s before and
// after every moment. The grid is continuous, a cut recording is not.
func mainsJumps(ctx context.Context, p *media.PCM) ([]analysis.Finding, string, error) {
	const fs, half = analysis.MainsRate, analysis.MainsRate // halves of 1 s
	if p.Duration() < 10 {
		return nil, "the recording is shorter than 10 s, the phase was not checked.", nil
	}
	track, err := analysis.Mains(ctx, p, 0)
	if err != nil {
		return nil, "", err
	}
	base, err := analysis.MainsBase(ctx, p, track.Nominal)
	if err != nil {
		return nil, "", err
	}
	var jump []float64
	harmonic, noise := 0, math.Inf(1)
	for h := range analysis.MainsHarmonics {
		sum := make([]complex128, len(base)+1)
		amp := make([]float64, len(base))
		for i, v := range base {
			sum[i+1] = sum[i] + v[h]
			amp[i] = cmplx.Abs(v[h])
		}
		least := 0.3 * half * median(amp)
		if median(amp) < 1e-6 {
			continue
		}
		at := func(a int) complex128 { return sum[a+half] - sum[a] }
		d, all := make([]float64, len(base)), []float64{}
		for i := 2*half + 2; i+2*half+1 <= len(base); i++ {
			// Two values next to i overlap the other side.
			b1, b2 := at(i-2*half-2), at(i-half-2)
			a1, a2 := at(i), at(i+half)
			if min(cmplx.Abs(b1), cmplx.Abs(b2), cmplx.Abs(a1), cmplx.Abs(a2)) < least {
				continue
			}
			sb, sa := wrap(cmplx.Phase(b2)-cmplx.Phase(b1))/half, wrap(cmplx.Phase(a2)-cmplx.Phase(a1))/half
			before := cmplx.Phase(b2) + sb*(half/2+1)
			after := cmplx.Phase(a1) - sa*(half/2+1)
			d[i] = wrap(after - before)
			all = append(all, math.Abs(d[i]))
		}
		// The usual deviation tells how well this harmonic can be followed.
		if len(all) < len(base)/3 {
			continue
		}
		if m := median(all); m < noise {
			jump, harmonic, noise = d, h+1, m
		}
	}
	deg := 180 / math.Pi
	if jump == nil || noise*deg > 8 {
		return nil, "no hum that is steady enough, the phase was not checked.", nil
	}
	limit := max(30/deg, 9*noise)
	var out []analysis.Finding
	for i, v := range jump {
		a, b := max(0, i-2*half), min(len(jump), i+2*half)
		if math.Abs(v) < limit {
			continue
		}
		top := slices.IndexFunc(jump[a:b], func(x float64) bool { return math.Abs(x) > math.Abs(v) })
		if top >= 0 {
			continue
		}
		t, f := float64(i)/fs, track.Nominal*float64(harmonic)
		out = append(out, analysis.Finding{Kind: "splice", Title: "Jump of mains phase",
			Detail:   fmt.Sprintf("The phase of hum at %.0f Hz jumps by %.0f°, usually it deviates by %.1f°; typical of a cut", f, v*deg, noise*deg),
			Severity: 0.8, T0: max(0, t-0.15), T1: t + 0.15, F0: f - 5, F1: f + 5})
	}
	return out, fmt.Sprintf("phase of %.0f Hz hum followed with a deviation of %.1f°, %d jumps.", track.Nominal*float64(harmonic), noise*deg, len(out)), nil
}

// copies finds passages that are equal to earlier ones, sample by sample at 16
// bit. Hashes of 64 samples anchor the comparison.
func copies(ctx context.Context, p *media.PCM) ([]analysis.Finding, error) {
	const window, block = 64, 1 << 16
	const prime = 1099511628211
	lead := uint64(1)
	for range window {
		lead *= prime
	}
	ch := p.Channels
	round := func(v float32) int32 { return int32(math.Round(float64(v) * 32768)) }
	rd, ra, rb := p.NewReader(), p.NewReader(), p.NewReader()
	x := make([]float32, block*ch)
	ring := [window]int32{}
	seen := map[uint64]int64{}
	covered := map[int64]int64{} // lag -> end of the passage found
	least := int64(p.Rate / 10)
	h := uint64(0)
	var out []analysis.Finding

	const part = 2048
	xa, xb := make([]float32, part*ch), make([]float32, part*ch)
	// extend counts equal frames from a and b in one direction.
	extend := func(a, b, limit int64, dir int64) (int64, error) {
		n := int64(0)
		for n < limit {
			sa, sb := a+n, b+n
			if dir < 0 {
				sa, sb = a-n-part, b-n-part
			}
			if err := ra.Interleaved(sa, xa); err != nil {
				return n, err
			}
			if err := rb.Interleaved(sb, xb); err != nil {
				return n, err
			}
			for i := range int64(part) {
				k := i
				if dir < 0 {
					k = part - 1 - i
				}
				for c := range int64(ch) {
					if round(xa[k*int64(ch)+c]) != round(xb[k*int64(ch)+c]) {
						return n, nil
					}
				}
				if n++; n >= limit {
					break
				}
			}
		}
		return n, nil
	}
	for at := int64(0); at < p.Frames; at += block {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := rd.Interleaved(at, x); err != nil {
			return nil, err
		}
		for i := range min(block, p.Frames-at) {
			pos := at + i
			v := round(x[i*int64(ch)])
			h = h*prime + uint64(uint32(v)) + 1
			if pos >= window {
				h -= lead * (uint64(uint32(ring[pos%window])) + 1)
			}
			ring[pos%window] = v
			if pos < window || (h^h>>29)%512 != 0 {
				continue
			}
			// Silence and near silence repeat by themselves.
			if slices.Max(ring[:])-slices.Min(ring[:]) < 16 {
				continue
			}
			old, ok := seen[h]
			seen[h] = pos
			lag := pos - old
			if !ok || lag < least || pos < covered[lag] {
				continue
			}
			back, err := extend(old+1, pos+1, min(old+1, lag), -1)
			if err != nil {
				return nil, err
			}
			ahead, err := extend(old+1, pos+1, min(p.Frames-pos-1, lag), 1)
			if err != nil {
				return nil, err
			}
			a, b := pos+1-back, pos+1+ahead
			covered[lag] = b
			if b-a < least {
				continue
			}
			t0, t1, was := float64(a)/float64(p.Rate), float64(b)/float64(p.Rate), float64(a-lag)/float64(p.Rate)
			out = append(out, analysis.Finding{Kind: "copy", Title: "Copied passage",
				Detail:   fmt.Sprintf("%.2f s equal to the audio at %.3f s, sample by sample. Natural sound never repeats like this; electronic music does", t1-t0, was),
				Severity: 0.9, T0: t0, T1: t1, F1: float64(p.Rate) / 2})
			if len(out) == most {
				return out, nil
			}
		}
	}
	return out, nil
}

// backgroundSteps compares the quietest moments of the 3 s before and after.
func backgroundSteps(ctx context.Context, p *media.PCM) ([]analysis.Finding, error) {
	const bands, fs, side = 16, 10, 30
	n := 2048
	rate := float64(p.Rate)
	count := int(p.Duration() * fs)
	if count < 2*side {
		return nil, nil
	}
	top := min(12000, 0.45*rate)
	edge := func(b int) int {
		return max(1, int(100*math.Pow(top/100, float64(b)/bands)/rate*float64(n)))
	}
	lv := make([][bands]float64, count)
	err := analysis.Parallel(ctx, count, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, "hann"), p.NewReader()
		raw, mono, pow, sum := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1), make([]float64, n/2+1)
		return func(i int) error {
			clear(sum)
			for k := range 2 {
				if err := rd.Interleaved(int64((float64(i)+float64(k)/2)/fs*rate), raw); err != nil {
					return err
				}
				media.Mix(raw, p.Channels, "mix", mono)
				sp.Power(mono, pow)
				for b, v := range pow {
					sum[b] += v
				}
			}
			for b := range bands {
				s := 0.0
				for _, v := range sum[edge(b):max(edge(b)+1, edge(b+1))] {
					s += v
				}
				lv[i][b] = max(dsp.DB(s), -110)
			}
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	quiet := func(a, b int) (q [bands]float64) {
		col := make([]float64, b-a)
		for k := range bands {
			for i := range col {
				col[i] = lv[a+i][k]
			}
			slices.Sort(col)
			q[k] = col[len(col)/10]
		}
		return
	}
	score, change := make([]float64, count), make([]float64, count)
	for i := side; i+side < count; i++ {
		a, b := quiet(i-side, i), quiet(i+1, i+1+side)
		var d, signed []float64
		for k := range bands {
			d, signed = append(d, math.Abs(b[k]-a[k])), append(signed, b[k]-a[k])
		}
		score[i], change[i] = median(d), median(signed)
	}
	var out []analysis.Finding
	for i, s := range score {
		if s < 6 || s < slices.Max(score[max(0, i-side):min(count, i+side+1)]) || (i > 0 && score[i-1] == s) {
			continue
		}
		t := (float64(i) + 0.5) / fs
		out = append(out, analysis.Finding{Kind: "background", Title: "Background changes",
			Detail:   fmt.Sprintf("The quietest level of half of the bands differs by %.0f dB or more before and after (typically %+.0f dB); another place, device or time", s, change[i]),
			Severity: 0.35, T0: max(0, t-0.2), T1: t + 0.2, F0: 100, F1: top})
	}
	return out, nil
}
