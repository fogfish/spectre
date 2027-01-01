package analysis

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Fundamental frequencies of engines, propellers and rotors, 1 % apart.
const (
	combLow   = 14.0
	combHigh  = 260.0
	combStep  = 1.01
	combTop   = 1600.0 // harmonics above are smeared by changes of speed
	combJump  = 5      // steps per frame: about 30 % per second
	combLines = 16
)

// track is the course of the strongest harmonic series over time.
type track struct {
	dt    float64
	f     []float64 // fundamental, Hz
	score []float64 // lines above the gaps between them, dB
	lines []float64 // share of harmonics that stand out
	low   []float64 // the same for harmonics below the notes of horns
	level []float64 // 200 Hz to 4 kHz, dB
}

// harmonicTrack follows one fundamental through the recording. Every frame
// scores each candidate by the level at its multiples minus the level halfway
// between: this rejects half and double of the true fundamental. Dynamic
// programming then picks the path that changes smoothly.
func harmonicTrack(ctx context.Context, p *media.PCM) (*track, error) {
	n := fftSize(p.Rate, 0.6)
	hop := n / 4
	frames := int(p.Frames / int64(hop))
	hz := float64(p.Rate) / float64(n)
	var cand []float64
	for f := combLow; f < combHigh; f *= combStep {
		cand = append(cand, f)
	}
	nc := len(cand)
	top := min(n/2-1, int((combTop+combHigh)/hz))
	tr := &track{dt: float64(hop) / float64(p.Rate), f: make([]float64, frames), score: make([]float64, frames),
		lines: make([]float64, frames), low: make([]float64, frames), level: make([]float64, frames)}
	score, lines, low := make([]float32, frames*nc), make([]float32, frames*nc), make([]float32, frames*nc)

	err := Parallel(ctx, frames, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, "hann"), p.NewReader()
		raw, mono, pow := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1)
		db, s, w := make([]float64, top+1), make([]float64, top+1), make([]float64, 0, 41)
		return func(t int) error {
			if err := rd.Interleaved(int64(t)*int64(hop)+int64(hop/2)-int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			sp.Power(mono, pow)
			sum := 0.0
			for _, v := range pow[int(200/hz):min(len(pow), int(4000/hz))] {
				sum += v
			}
			tr.level[t] = dsp.DB(sum)
			for b := range db {
				db[b] = dsp.DB(pow[b])
			}
			// Salience: level above the median of the surroundings.
			mid := 0.0
			for b := range s {
				if b%4 == 0 {
					w = append(w[:0], db[max(1, b-20):min(len(db), b+21)]...)
					slices.Sort(w)
					mid = w[len(w)/2]
				}
				s[b] = max(0, min(20, db[b]-mid))
				if db[b] < -100 {
					s[b] = 0
				}
			}
			at := func(f float64) float64 {
				b := int(math.Round(f / hz))
				return max(s[b-1], s[b], s[b+1])
			}
			for c, f := range cand {
				m := max(5, min(combLines, int(combTop/f)))
				on, off, hit, deep, under := 0.0, 0.0, 0, 0, 0
				for h := 1; h <= m; h++ {
					v := at(float64(h) * f)
					on += v
					off += at((float64(h) + 0.5) * f)
					if v > 8 {
						hit++
					}
					if float64(h)*f < hornLow {
						under++
						if v > 8 {
							deep++
						}
					}
				}
				score[t*nc+c] = float32((on - off) / float64(m))
				lines[t*nc+c] = float32(hit) / float32(m)
				low[t*nc+c] = float32(deep) / float32(under)
			}
			return nil
		}
	})
	if err != nil || frames == 0 {
		return tr, err
	}

	from := make([]int8, frames*nc)
	best, next := make([]float64, nc), make([]float64, nc)
	for t := range frames {
		for c := range nc {
			b, d := math.Inf(-1), 0
			for j := max(-combJump, -c); j <= min(combJump, nc-1-c); j++ {
				if v := best[c+j] - 0.4*math.Abs(float64(j)); v > b {
					b, d = v, j
				}
			}
			next[c], from[t*nc+c] = b+float64(score[t*nc+c]), int8(d)
		}
		best, next = next, best
	}
	c := 0
	for i, v := range best {
		if v > best[c] {
			c = i
		}
	}
	for t := frames - 1; t >= 0; t-- {
		tr.f[t], tr.score[t], tr.lines[t], tr.low[t] = cand[c], float64(score[t*nc+c]), float64(lines[t*nc+c]), float64(low[t*nc+c])
		c += int(from[t*nc+c])
	}
	return tr, nil
}

const (
	soundSpeed  = 343.0
	motorHigh   = 140.0 // above are bells, insects and voices
	motorShort  = 2.5   // seconds
	passRise    = 8.0   // dB above the quieter moments on both sides
	passRipple  = 1.1   // dB, fluctuation of level tolerated in a pass
	passLines   = 4.0   // dB, more is a chord and not noise
	passLongest = 45.0  // seconds from the peak to either side
)

// vehicles finds engines, propellers and rotors by their harmonic series,
// vehicles passing by from noise that swells and fades smoothly, aircraft by a
// whine of falling pitch, and horns.
func vehicles(ctx context.Context, p *media.PCM, k float64) ([]Finding, error) {
	if p.Duration() < motorShort {
		return nil, nil
	}
	tr, err := harmonicTrack(ctx, p)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, f := range tr.motors(k) {
		spoken, err := tr.spoken(ctx, p, f)
		if err != nil {
			return nil, err
		}
		if !spoken {
			out = append(out, f)
		}
	}
	engines := slices.Clone(out)
	for _, f := range tr.passes(k) {
		// The harmonic series is the better evidence for the same sound.
		if !slices.ContainsFunc(out, func(m Finding) bool { return sameTime(f, m) }) {
			out = append(out, f)
		}
	}
	out = slices.DeleteFunc(out, tr.musical)
	peaks, dt, err := peaksOf(ctx, p, whine, min(flyOver, hornOver*math.Sqrt(k)))
	if err != nil {
		return nil, err
	}
	low, lowDT, err := peaksOf(ctx, p, drone, flyOver)
	if err != nil {
		return nil, err
	}
	// A drone lasts long: an engine heard for a moment of it does not explain it.
	known := engines
	for _, f := range flyovers(low, drone, lowDT, k) {
		if !slices.ContainsFunc(engines, func(m Finding) bool { return min(f.T1, m.T1)-max(f.T0, m.T0) > 0.5*(f.T1-f.T0) }) {
			out, known = append(out, f), append(known, f)
		}
	}
	for _, f := range flyovers(peaks, whine, dt, k) {
		if !slices.ContainsFunc(known, func(m Finding) bool { return sameTime(f, m) }) {
			out = append(out, f)
		}
	}
	out = append(out, horns(peaks, tr, dt, k)...)
	for i := range out {
		out[i].T1 = min(out[i].T1, p.Duration())
		out[i].F1 = min(out[i].F1, float64(p.Rate)/2)
	}
	return out, nil
}

// sameTime tells that two findings share most of the shorter one.
func sameTime(a, b Finding) bool {
	return min(a.T1, b.T1)-max(a.T0, b.T0) > 0.5*min(a.T1-a.T0, b.T1-b.T0)
}

// motors finds passages with a strong harmonic series of a low fundamental
// that lasts.
func (tr *track) motors(k float64) []Finding {
	score := medians(tr.score, 2)
	var runs []span
	for t, v := range score {
		if v >= 4.5*k && tr.f[t] <= motorHigh {
			runs = append(runs, span{int64(t), int64(t + 1), 1})
		}
	}
	var out []Finding
	for _, r := range merge(runs, int64(0.7/tr.dt)) {
		sec := float64(r.b-r.a) * tr.dt
		if sec < motorShort {
			continue
		}
		f := tr.f[r.a:r.b]
		mid, lo, hi := median(f), quantile(f, 0.05), quantile(f, 0.95)
		if mainsLike(lo, hi) {
			continue
		}
		over := median(tr.score[r.a:r.b])
		title := "Engine, propeller or rotor"
		detail := fmt.Sprintf("Harmonic series of %.0f Hz (%.0f to %.0f Hz) for %.0f s, lines %.0f dB above the gaps; other motors sound alike",
			mid, lo, hi, sec, over)
		if v, ok := tr.doppler(int(r.a), int(r.b)); ok {
			title = "Vehicle passing by"
			detail = fmt.Sprintf("%s. Pitch falls at the loudest moment as by Doppler shift at %.0f km/h or more", detail, 3.6*v)
		}
		out = append(out, Finding{Kind: "vehicle", Title: title, Detail: detail,
			Severity: 0.3 + over/40, T0: float64(r.a) * tr.dt, T1: float64(r.b) * tr.dt,
			F0: 0.9 * lo, F1: min(combTop, combLines*hi)})
	}
	return out
}

// mainsLike tells a transformer or a fan locked to the grid from an engine.
func mainsLike(lo, hi float64) bool {
	for _, f := range []float64{50, 60, 100, 120} {
		if lo > 0.985*f && hi < 1.015*f {
			return true
		}
	}
	return false
}

// musical tells a bass line from engines: a tune holds several pitches, and
// all of them fit one grid of semitones, whatever it is tuned to. The pitch of
// an engine glides, and where it rests is arbitrary. Only the surroundings of
// the passage count: a film may have both music and vehicles.
func (tr *track) musical(f Finding) bool {
	const hold, around = 0.5, 30.0 // seconds
	from := max(0, int((f.T0-around)/tr.dt))
	to := min(len(tr.f), int((f.T1+around)/tr.dt))
	var (
		sum   complex128
		votes int
		notes = map[int]bool{}
	)
	for a := from; a < to; {
		b := a
		for b < to && tr.score[b] >= 3 && math.Abs(tr.f[b]/tr.f[a]-1) < 1.5*(combStep-1) {
			b++
		}
		if float64(b-a)*tr.dt >= hold {
			st := 12 * math.Log2(median(tr.f[a:b])/55)
			sum += cmplx.Rect(1, 2*math.Pi*st)
			notes[int(math.Round(st))] = true
			votes++
		}
		a = max(b, a+1)
	}
	return votes >= 5 && len(notes) >= 3 && cmplx.Abs(sum) > 0.68*float64(votes)
}

// doppler estimates the speed of a source that passes: pitch is steady before
// and after the loudest moment, and lower after it.
func (tr *track) doppler(a, b int) (float64, bool) {
	level := smooth(tr.level[a:b], int(0.5/tr.dt))
	top := 0
	for i, v := range level {
		if v > level[top] {
			top = i
		}
	}
	near, far := int(1/tr.dt), int(4/tr.dt)
	if top < near+near || len(level)-top < near+near {
		return 0, false
	}
	before, after := tr.f[a+max(0, top-far):a+top-near], tr.f[a+top+near:min(b, a+top+far)]
	if level[top]-level[max(0, top-far)] < 4 || level[top]-level[min(len(level)-1, top+far)] < 4 {
		return 0, false
	}
	for _, x := range [][]float64{before, after} {
		if quantile(x, 0.9) > 1.04*quantile(x, 0.1) {
			return 0, false
		}
	}
	r := median(before) / median(after)
	if r < 1.04 || r > 2 {
		return 0, false
	}
	return soundSpeed * (r - 1) / (r + 1), true
}

// passes finds smooth swells of noise: a vehicle comes closer and leaves.
func (tr *track) passes(k float64) []Finding {
	level := smooth(tr.level, int(0.6/tr.dt))
	reach := int(passLongest / tr.dt)
	var out []Finding
	for t := 1; t < len(level)-1; {
		// foot walks down from the peak until the level returns.
		foot := func(dir int) int {
			low := t
			for i := t; i >= 0 && i < len(level) && (i-t)*dir <= reach; i += dir {
				if level[i] > level[t] || level[i] > level[low]+3 {
					break
				}
				if level[i] < level[low] {
					low = i
				}
			}
			return low
		}
		if level[t] < level[t-1] || level[t] <= level[t+1] || level[t] < -70 {
			t++
			continue
		}
		a, b := foot(-1), foot(1)
		rise := level[t] - max(level[a], level[b])
		if rise < passRise*k {
			t++
			continue
		}
		// The sound lasts while it is within the upper half of the swell.
		i, j := t, t
		for ; i > a && level[i] > level[t]-rise/2; i-- {
		}
		for ; j < b && level[j] > level[t]-rise/2; j++ {
		}
		ripple := 0.0
		for x := i; x <= j; x++ {
			ripple += math.Abs(tr.level[x] - level[x])
		}
		ripple /= float64(j - i + 1)
		lines := median(tr.score[i : j+1])
		sec := float64(j-i) * tr.dt
		if sec >= 2 && ripple < passRipple*k && lines < passLines {
			out = append(out, Finding{Kind: "vehicle", Title: "Possible vehicle passing by",
				Detail:   fmt.Sprintf("Noise swells by %.0f dB and fades smoothly, %.0f s at half height; wind and surf can do the same", rise, sec),
				Severity: 0.2 + rise/100, T0: float64(i) * tr.dt, T1: float64(j+1) * tr.dt, F0: 200, F1: 4000})
		}
		t = max(t+1, b)
	}
	return out
}

func quantile(x []float64, q float64) float64 {
	s := slices.Clone(x)
	slices.Sort(s)
	return s[int(q*float64(len(s)-1))]
}

// medians is a running median over 2r+1 values.
func medians(x []float64, r int) []float64 {
	out := make([]float64, len(x))
	for i := range x {
		out[i] = median(x[max(0, i-r):min(len(x), i+r+1)])
	}
	return out
}

// smooth is a running mean over 2r+1 values, applied twice.
func smooth(x []float64, r int) []float64 {
	for range 2 {
		out := make([]float64, len(x))
		for i := range x {
			w := x[max(0, i-r):min(len(x), i+r+1)]
			for _, v := range w {
				out[i] += v
			}
			out[i] /= float64(len(w))
		}
		x = out
	}
	return x
}
