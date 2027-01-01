package analysis

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// search is a band where lines are looked for, and the window that suits it:
// long windows separate low lines from noise, short ones follow fast changes.
type search struct {
	low, high float64 // Hz
	window    float64 // seconds
	least     float64 // seconds, the shortest fall of an aircraft
	gap       float64 // seconds without a peak that a line survives
	trend     float64 // seconds between the pitches compared for wobble
	over      float64 // dB, median of a falling line at default sensitivity
}

var (
	whine = search{low: 250, high: 3500, window: 0.17, least: 5, gap: 0.5, trend: 0.26} // insects are above
	// Engines that change speed are common here: only strong lines count.
	drone = search{low: 60, high: 250, window: 1.4, least: 20, gap: 3, trend: 4, over: 14}
)

// peak is a narrow maximum of the spectrum at one moment.
type peak struct{ f, over float32 } // Hz, dB above the surroundings

// line is a narrow peak followed over time. Frames without a peak are skipped.
type line struct {
	t    []int
	f    []float64
	over []float64
}

func (l *line) start() int { return l.t[0] }
func (l *line) end() int   { return l.t[len(l.t)-1] }

// peaksOf lists narrow peaks at every frame and the frame step in seconds.
func peaksOf(ctx context.Context, p *media.PCM, band search, least float64) ([][]peak, float64, error) {
	n := fftSize(p.Rate, band.window)
	hop := n / 4
	frames := int(p.Frames / int64(hop))
	hz := float64(p.Rate) / float64(n)
	from, to := int(band.low/hz), min(n/2-1, int(band.high/hz))
	out := make([][]peak, frames)
	const around = 20 // bins to either side
	err := Parallel(ctx, frames, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, "hann"), p.NewReader()
		raw, mono, pow := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1)
		db, w := make([]float64, n/2+1), make([]float64, 0, 2*around+1)
		return func(t int) error {
			if err := rd.Interleaved(int64(t)*int64(hop)+int64(hop/2)-int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			sp.Power(mono, pow)
			for b := range db {
				db[b] = dsp.DB(pow[b])
			}
			for b := from; b < to; b++ {
				l, c, r := db[b-1], db[b], db[b+1]
				if c < -110 || c < l || c <= r {
					continue
				}
				w = append(w[:0], db[max(1, b-around):min(len(db), b+around+1)]...)
				slices.Sort(w)
				over := c - w[len(w)/2]
				if over < least {
					continue
				}
				d := 0.0
				if q := l - 2*c + r; q < 0 {
					d = 0.5 * (l - r) / q
				}
				out[t] = append(out[t], peak{float32((float64(b) + d) * hz), float32(over)})
			}
			return nil
		}
	})
	return out, float64(hop) / float64(p.Rate), err
}

// link joins peaks of successive frames into lines. A line expects to go on
// with its slope, may deviate from it by tol (relative), and ends after gap
// frames without a peak. Stronger lines choose first.
func link(peaks [][]peak, least, tol float64, gap int) []*line {
	var open, done []*line
	for t, ps := range peaks {
		used := make([]bool, len(ps))
		slices.SortStableFunc(open, func(a, b *line) int { return len(b.t) - len(a.t) })
		rest := open[:0]
		for _, l := range open {
			n := len(l.t)
			want := l.f[n-1]
			if m := max(0, n-12); n-m >= 6 {
				want += (l.f[n-1] - l.f[m]) / float64(l.t[n-1]-l.t[m]) * float64(t-l.t[n-1])
			}
			best, dist := -1, tol
			for i, p := range ps {
				if d := math.Abs(float64(p.f)/want - 1); !used[i] && float64(p.over) >= least && d < dist {
					best, dist = i, d
				}
			}
			if best >= 0 {
				used[best] = true
				l.t, l.f, l.over = append(l.t, t), append(l.f, float64(ps[best].f)), append(l.over, float64(ps[best].over))
			}
			if t-l.end() > gap {
				done = append(done, l)
			} else {
				rest = append(rest, l)
			}
		}
		open = rest
		for i, p := range ps {
			if !used[i] && float64(p.over) >= least {
				open = append(open, &line{t: []int{t}, f: []float64{float64(p.f)}, over: []float64{float64(p.over)}})
			}
		}
	}
	return append(done, open...)
}

const (
	flyFall   = 1.05 // ratio of pitch
	flyOver   = 8.0  // dB above the surroundings
	hornLow   = 280.0
	hornHigh  = 560.0 // Hz, range of the notes of horns
	hornNear  = 5.0   // seconds between beeps of one finding
	hornOver  = 14.0  // dB above the surroundings
	hornAgain = 60.0  // seconds
	hornLong  = 0.5   // seconds; a shorter single note may be a voice
)

// flyovers finds aircraft by a faint whine of engines whose pitch falls for
// many seconds. The pitch of a source that passes at distance d with speed v
// changes during about d/v: seconds mean that it is far and fast. The drone of
// propellers and rotors is lower, and falls for longer.
func flyovers(peaks [][]peak, band search, dt, k float64) []Finding {
	type fall struct {
		t0, t1, hi, lo, from, to, over float64
	}
	var all []fall
	for _, l := range link(peaks, flyOver, 0.012, int(band.gap/dt)) {
		n, sec := len(l.t), float64(l.end()-l.start()+1)*dt
		// Chance alignments of noise fill less than half of the frames.
		if sec < band.least || float64(n)*dt/sec < 0.45+0.1*k {
			continue
		}
		if median(l.over) < max(flyOver, band.over*math.Sqrt(k)) {
			continue
		}
		e := n/8 + 1
		a, b := median(l.f[:e]), median(l.f[n-e:])
		up, down := 0.0, 0.0
		step := max(1, int(math.Round(band.trend/dt)))
		for i := step; i < n; i += step {
			if d := l.f[i] - l.f[i-step]; d > 0 {
				up += d
			} else {
				down -= d
			}
		}
		if a/b < flyFall || up > 0.3*down {
			continue
		}
		all = append(all, fall{float64(l.start()) * dt, float64(l.end()+1) * dt,
			slices.Max(l.f), slices.Min(l.f), a, b, median(l.over)})
	}
	slices.SortFunc(all, func(a, b fall) int { return cmp.Compare(a.t0, b.t0) })
	// Overtones and pieces of one passage make one finding.
	var joined []fall
	for _, f := range all {
		if n := len(joined); n > 0 && f.t0 < joined[n-1].t1+5 {
			j := &joined[n-1]
			j.t1, j.hi, j.lo = max(j.t1, f.t1), max(j.hi, f.hi), min(j.lo, f.lo)
			if f.from/f.to > j.from/j.to {
				j.from, j.to, j.over = f.from, f.to, f.over
			}
			continue
		}
		joined = append(joined, f)
	}
	var out []Finding
	for _, f := range joined {
		r := f.from / f.to
		out = append(out, Finding{Kind: "vehicle", Title: "Possible aircraft flying over",
			Detail: fmt.Sprintf("A line %.0f dB above its surroundings falls smoothly from %s to %s, as by Doppler shift at %.0f km/h or more; a motor that slows down can do the same",
				f.over, Hz(f.from), Hz(f.to), 3.6*soundSpeed*(r-1)/(r+1)),
			Severity: 0.3 + f.over/50, T0: f.t0, T1: f.t1, F0: 0.97 * f.lo, F1: 1.03 * f.hi})
	}
	return out
}

// beep is a group of steady lines that sound together.
type beep struct {
	t0, t1 int
	f      []float64
	over   float64
}

// beepsOf finds three or more steady lines that start together and are
// overtones of a few notes in the range of horns.
func beepsOf(peaks [][]peak, dt, least float64) []beep {
	var lines []*line
	for _, l := range link(peaks, least, 0.012, 1) {
		sec := float64(l.end()-l.start()+1) * dt
		if sec >= 0.15 && sec <= 8 && quantile(l.f, 0.9) < 1.012*quantile(l.f, 0.1) && !lasting(peaks, l, int(10/dt)) {
			lines = append(lines, l)
		}
	}
	slices.SortStableFunc(lines, func(a, b *line) int { return a.start() - b.start() })
	var beeps, unsure []beep
	for i := 0; i < len(lines); {
		b := beep{t0: lines[i].start(), t1: lines[i].end()}
		var over, long []float64
		j := i
		for ; j < len(lines) && float64(lines[j].start()-b.t0)*dt <= 0.25 && lines[j].start() <= b.t1; j++ {
			f := median(lines[j].f)
			b.t1 = max(b.t1, lines[j].end())
			b.f = append(b.f, f)
			over = append(over, median(lines[j].over))
			long = append(long, float64(lines[j].end()-lines[j].start()+1)*dt)
		}
		slices.Sort(b.f)
		b.over = median(over)
		if n := notes(b.f); len(b.f) >= 3 && (n > 1 || n == 1 && median(long) >= hornLong) {
			beeps = append(beeps, b)
			i = j
		} else {
			if len(b.f) >= 3 {
				unsure = append(unsure, b)
			}
			i++
		}
	}
	// A horn is blown again: three lines of a clear beep nearby are enough.
	for _, c := range slices.Clone(beeps) {
		for _, b := range unsure {
			near := float64(max(b.t0-c.t1, c.t0-b.t1))*dt < hornAgain
			if near && common(b.f, c.f, 0.01) >= 3 && !overlaps(beeps, b) {
				beeps = append(beeps, b)
			}
		}
	}
	slices.SortFunc(beeps, func(a, b beep) int { return a.t0 - b.t0 })
	return beeps
}

// explains tells that the lines belong to the harmonic series of an engine or a
// bass note. The notes of a horn may fit a low series too, but nothing sounds
// below them.
func (tr *track) explains(b beep, dt float64) bool {
	from := min(len(tr.f), int(float64(b.t0)*dt/tr.dt))
	to := min(len(tr.f), int(float64(b.t1)*dt/tr.dt)+1)
	if from >= to || median(tr.low[from:to]) < 0.35 {
		return false
	}
	f, n := median(tr.f[from:to]), 0
	for _, x := range b.f {
		if h := x / f; math.Abs(h-math.Round(h)) < 0.15 {
			n++
		}
	}
	return float64(n) >= 0.7*float64(len(b.f))
}

// common counts the lines of a that b has too.
func common(a, b []float64, tol float64) int {
	n := 0
	for _, x := range a {
		if slices.ContainsFunc(b, func(y float64) bool { return math.Abs(x/y-1) < tol }) {
			n++
		}
	}
	return n
}

func overlaps(beeps []beep, b beep) bool {
	return slices.ContainsFunc(beeps, func(o beep) bool { return o.t0 <= b.t1 && b.t0 <= o.t1 })
}

// horns finds beeps of vehicles.
func horns(peaks [][]peak, tr *track, dt, k float64) []Finding {
	beeps := beepsOf(peaks, dt, hornOver*math.Sqrt(k))
	if k < 1 {
		// Faint lines may confuse the notes of a clear beep.
		for _, b := range beepsOf(peaks, dt, hornOver) {
			if !overlaps(beeps, b) {
				beeps = append(beeps, b)
			}
		}
		slices.SortFunc(beeps, func(a, b beep) int { return a.t0 - b.t0 })
	}
	beeps = slices.DeleteFunc(beeps, func(b beep) bool { return tr.explains(b, dt) })

	var out []Finding
	for i := 0; i < len(beeps); {
		j, end := i+1, beeps[i].t1
		for j < len(beeps) && float64(beeps[j].t0-end)*dt < hornNear {
			end = max(end, beeps[j].t1)
			j++
		}
		group := beeps[i:j]
		if !melodic(beeps, group[0].t0, end, int(30/dt)) {
			best := slices.MaxFunc(group, func(a, b beep) int { return cmp.Compare(a.over, b.over) })
			lo, hi := best.f[0], best.f[len(best.f)-1]
			for _, b := range group {
				lo, hi = min(lo, b.f[0]), max(hi, b.f[len(b.f)-1])
			}
			title := "Vehicle horn"
			if len(group) > 1 {
				title = fmt.Sprintf("Vehicle horn, %d beeps", len(group))
			}
			out = append(out, Finding{Kind: "vehicle", Title: title,
				Detail: fmt.Sprintf("%d steady lines start together, the lowest at %s, %s and %s, %.0f dB above their surroundings; a chord or an alarm can look the same",
					len(best.f), Hz(best.f[0]), Hz(best.f[1]), Hz(best.f[2]), best.over),
				Severity: 0.3 + best.over/50, T0: float64(group[0].t0) * dt, T1: float64(end+1) * dt, F0: 0.97 * lo, F1: 1.03 * hi})
		}
		i = j
	}
	return out
}

// lasting tells that a line is a piece of a tone that is there all the time.
func lasting(peaks [][]peak, l *line, around int) bool {
	f, seen, all := median(l.f), 0, 0
	for t := max(0, l.start()-around); t < min(len(peaks), l.end()+around+1); t++ {
		if t >= l.start()-2 && t <= l.end()+2 {
			continue
		}
		all++
		if slices.ContainsFunc(peaks[t], func(p peak) bool { return math.Abs(float64(p.f)/f-1) < 0.01 }) {
			seen++
		}
	}
	return float64(seen) > 0.4*float64(all)
}

// notes counts the notes of a horn that explain the lines f, in ascending
// order, as their overtones. It is 0 if too many lines are left over: voices
// and bells have lines that fit no such notes.
func notes(f []float64) int {
	over := func(x, note float64) bool {
		h := math.Round(x / note)
		return h >= 1 && math.Abs(x/(h*note)-1) < 0.008
	}
	var base, rest []float64
	for _, x := range f {
		if x > hornLow && x < hornHigh && (len(base) == 0 || x > 1.1*base[len(base)-1]) {
			base = append(base, x)
		}
	}
	if len(base) == 0 {
		return 0
	}
	for _, x := range f {
		if !slices.ContainsFunc(base, func(b float64) bool { return over(x, b) }) {
			rest = append(rest, x)
		}
	}
	heard := len(base)
	// A note may be too weak itself: its octave and two more overtones explain
	// lines, but it does not count, since voices have such series.
	for _, x := range slices.Clone(rest) {
		if x < 2*hornLow || x > 2*hornHigh {
			continue
		}
		left := slices.DeleteFunc(slices.Clone(rest), func(y float64) bool { return over(y, x/2) })
		if len(rest)-len(left) >= 3 {
			base, rest = append(base, x/2), left
		}
	}
	if len(base) > 4 || float64(len(rest)) > 0.2*float64(len(f)) {
		return 0
	}
	return heard
}

// melodic tells music from horns: a horn repeats its notes, a tune has many.
func melodic(beeps []beep, t0, t1, around int) bool {
	var kinds []beep
	for _, b := range beeps {
		if b.t1 < t0-around || b.t0 > t1+around {
			continue
		}
		if !slices.ContainsFunc(kinds, func(o beep) bool {
			return common(b.f, o.f, 0.015) >= max(2, (min(len(b.f), len(o.f))+1)/2)
		}) {
			kinds = append(kinds, b)
		}
	}
	return len(kinds) >= 4
}
