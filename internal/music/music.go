// Package music describes recordings in musical terms: tempo, key, chords,
// notes and sections.
package music

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// MaxRange limits one request, seconds.
const MaxRange = 15 * 60

// Names of pitch classes.
var Names = [12]string{"C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B"}

// NoteName of a MIDI number, for example 69 is A4.
func NoteName(midi int) string { return fmt.Sprintf("%s%d", Names[((midi%12)+12)%12], midi/12-1) }

// Tempo of the recording.
type Tempo struct {
	BPM        float64   `json:"bpm"`
	Confidence float64   `json:"confidence"` // 0..1, periodicity of onsets
	Beats      []float64 `json:"beats"`      // seconds
}

// Key that lasts longest.
type Key struct {
	Name       string  `json:"name"`
	Confidence float64 `json:"confidence"` // 0..1, lead over the runner-up
	Runner     string  `json:"runnerUp"`
	Tuning     float64 `json:"tuning"` // cents relative to A4 = 440 Hz
}

// Chord is a major or minor triad; N means no chord.
type Chord struct {
	T0   float64 `json:"t0"`
	T1   float64 `json:"t1"`
	Name string  `json:"name"`
}

// Note of a single voice.
type Note struct {
	T0    float64 `json:"t0"`
	T1    float64 `json:"t1"`
	MIDI  int     `json:"midi"`
	Name  string  `json:"name"`
	Cents float64 `json:"cents"`
	Level float64 `json:"level"` // dBFS RMS
}

// Section is a part of the form. Equal labels sound alike.
type Section struct {
	T0         float64 `json:"t0"`
	T1         float64 `json:"t1"`
	Label      string  `json:"label"`
	Loudness   float64 `json:"lufs"`
	Key        string  `json:"key"`
	BPM        float64 `json:"bpm"`             // 0 if unknown
	Confidence float64 `json:"tempoConfidence"` // 0..1
	Voiced     float64 `json:"voiced"`
}

// Description of a time range. Times are positions in the recording.
type Description struct {
	T0       float64     `json:"t0"`
	T1       float64     `json:"t1"`
	Loudness float64     `json:"lufs"`
	Range    float64     `json:"lra"` // loudness range, LU
	Tempo    Tempo       `json:"tempo"`
	Key      Key         `json:"key"`
	Keys     []KeySpan   `json:"keys"`
	Chroma   [12]float64 `json:"chroma"` // share of each pitch class from C, maximum 1
	Chords   []Chord     `json:"chords"`
	Voiced   float64     `json:"voiced"` // part of time with one clear pitch
	Notes    []Note      `json:"notes,omitempty"`
	Sections []Section   `json:"sections"`
	Limits   string      `json:"limits"`
}

const limits = "Tempo is assumed constant within a section and may be half or double; a section keeps the tempo of the whole range unless another is clearly stronger. Chords are triads only. A key confidence near 0 means that the runner-up fits as well. Notes are listed only for sections with one clear voice (voiced of at least 0.3)."

// singleVoice is the least voiced part of a section with usable notes.
const singleVoice = 0.3

func fftSize(rate int, seconds float64) int {
	return 1 << max(6, int(math.Round(math.Log2(float64(rate)*seconds))))
}

func round(x float64, digits int) float64 {
	u := math.Pow(10, float64(digits))
	return math.Round(x*u) / u
}

// frames computes power spectra centred at t0 + i*hop.
func frames(ctx context.Context, p *media.PCM, t0 float64, count, hop, n int, window string, f func(i int, pow []float64)) error {
	return analysis.Parallel(ctx, count, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, window), p.NewReader()
		raw, mono, pow := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1)
		return func(i int) error {
			if err := rd.Interleaved(int64(t0*float64(p.Rate))+int64(i)*int64(hop)-int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			sp.Power(mono, pow)
			f(i, pow)
			return nil
		}
	})
}

// Describe analyses a time range.
func Describe(ctx context.Context, p *media.PCM, t0, t1 float64) (*Description, error) {
	if t1-t0 > MaxRange {
		return nil, fmt.Errorf("the range is longer than %d minutes, select a part", MaxRange/60)
	}
	if t1-t0 < 0.5 {
		return nil, errors.New("the range is too short")
	}
	d := &Description{T0: t0, T1: t1, Limits: limits}
	loud, err := analysis.NewLoudnessCurve(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	d.Loudness, d.Range = round(loud.Integrated(t0, t1), 1), round(loud.Range(), 1)
	on, err := onsets(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	d.Tempo = on.tempo(0)
	c, err := NewChromagram(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	d.Chroma, _ = c.mean(t0, t1)
	for i, v := range d.Chroma {
		d.Chroma[i] = round(v, 2)
	}
	d.Chords = c.chords(d.Tempo.Beats, t1)
	d.Key, d.Keys = c.keys(d.Chords, t1)
	d.Sections = sections(c, on, d.Keys, t1)
	all, pitched, err := notes(ctx, p, t0, t1)
	if err != nil {
		return nil, err
	}
	d.Voiced = share(pitched, 0, 1)
	for i := range d.Sections {
		s := &d.Sections[i]
		s.Loudness = round(loud.Integrated(s.T0, s.T1), 1)
		tempo := on.part(s.T0, s.T1).tempo(d.Tempo.BPM)
		s.BPM, s.Confidence = tempo.BPM, tempo.Confidence
		s.Voiced = share(pitched, (s.T0-t0)/(t1-t0), (s.T1-t0)/(t1-t0))
		if s.Voiced < singleVoice {
			continue
		}
		for _, n := range all {
			if n.T0 >= s.T0 && n.T0 < s.T1 {
				d.Notes = append(d.Notes, n)
			}
		}
	}
	return d, nil
}

// share of true values between two relative positions.
func share(v []bool, from, to float64) float64 {
	n := float64(len(v))
	a, b := max(0, int(from*n)), min(len(v), int(math.Round(to*n)))
	k := 0
	for i := a; i < b; i++ {
		if v[i] {
			k++
		}
	}
	return round(float64(k)/float64(max(b-a, 1)), 2)
}

// onsetCurve is the increase of level over time and its source.
type onsetCurve struct {
	t0, hop float64 // seconds
	flux    []float64
	bands   [][]float64 // dB per frame
}

const fluxBands = 40

func onsets(ctx context.Context, p *media.PCM, t0, t1 float64) (*onsetCurve, error) {
	rate := float64(p.Rate)
	hop, n := p.Rate/100, fftSize(p.Rate, 0.04)
	o := &onsetCurve{t0: t0, hop: float64(hop) / rate}
	o.bands = make([][]float64, int((t1-t0)/o.hop))
	hz := rate / float64(n)
	top := min(16000, 0.95*rate/2)
	edge := func(b int) int { return int(30 * math.Pow(top/30, float64(b)/fluxBands) / hz) }
	err := frames(ctx, p, t0, len(o.bands), hop, n, "hann", func(i int, pow []float64) {
		v := make([]float64, fluxBands)
		for b := range v {
			a := max(1, edge(b))
			for _, x := range pow[a:max(a+1, edge(b+1))] {
				v[b] += x
			}
			v[b] = dsp.DB(v[b])
		}
		o.bands[i] = v
	})
	if err != nil {
		return nil, err
	}
	loud := -200.0
	for _, v := range o.bands {
		loud = max(loud, slices.Max(v))
	}
	for _, v := range o.bands {
		for b := range v {
			v[b] = max(v[b], loud-60, -90)
		}
	}
	raw := make([]float64, len(o.bands))
	for i := 1; i < len(raw); i++ {
		for b := range fluxBands {
			raw[i] += max(0, o.bands[i][b]-o.bands[i-1][b]) / fluxBands
		}
	}
	// Only what exceeds the mean of the surrounding second counts.
	o.flux = make([]float64, len(raw))
	sum := make([]float64, len(raw)+1)
	for i, v := range raw {
		sum[i+1] = sum[i] + v
	}
	dev := 0.0
	for i, v := range raw {
		a, b := max(0, i-50), min(len(raw), i+51)
		o.flux[i] = max(0, v-(sum[b]-sum[a])/float64(b-a))
		dev += o.flux[i] * o.flux[i]
	}
	if dev = math.Sqrt(dev / float64(max(len(raw), 1))); dev > 0.01 {
		for i := range o.flux {
			o.flux[i] /= dev
		}
	} else {
		clear(o.flux)
	}
	return o, nil
}

// part is the curve within a time range.
func (o *onsetCurve) part(t0, t1 float64) *onsetCurve {
	a := max(0, min(len(o.flux), int((t0-o.t0)/o.hop)))
	b := max(a, min(len(o.flux), int((t1-o.t0)/o.hop)))
	return &onsetCurve{t0: o.t0 + float64(a)*o.hop, hop: o.hop, flux: o.flux[a:b]}
}

// tempo prefers the expected BPM, if it is not 0, unless another is clearly
// stronger.
func (o *onsetCurve) tempo(expected float64) Tempo {
	out := Tempo{Beats: []float64{}}
	x := o.flux
	ac := func(lag int) float64 {
		s := 0.0
		for i := lag; i < len(x); i++ {
			s += x[i] * x[i-lag]
		}
		return s / float64(max(len(x)-lag, len(x)/4, 1))
	}
	lo, hi := int(60/240.0/o.hop), int(60/40.0/o.hop)
	if len(x) < 2*hi || ac(0) == 0 {
		return out
	}
	r := make([]float64, 4*hi+4)
	for l := range r {
		// Onsets jitter by a frame, so neighbours are added.
		r[l] = ac(l)
	}
	near := func(l int) float64 { return r[l] + 0.5*(r[max(l-1, 0)]+r[min(l+1, len(r)-1)]) }
	// The error of a lag grows with its multiple.
	peak := func(l, width int) float64 {
		s := 0.0
		for k := l - width; k <= l+width; k++ {
			s = max(s, near(k))
		}
		return s
	}
	best, lag, usual, same := 0.0, 0, 0.0, 0
	for l := lo; l <= hi; l++ {
		bpm := 60 / (float64(l) * o.hop)
		oct := math.Log2(bpm / 120)
		// Two and four beats tell the beat from a dotted rhythm.
		s := (near(l) + peak(2*l, 1) + peak(4*l, 2)) * math.Exp(-0.5*oct*oct)
		if s > best {
			best, lag = s, l
		}
		if expected > 0 && math.Abs(bpm/expected-1) < 0.04 && s > usual {
			usual, same = s, l
		}
	}
	if usual > 0.75*best {
		lag = same
	}
	if lag == 0 {
		return out
	}
	out.Confidence = round(max(0, min(1, near(lag)/near(0))), 2)

	// Beats: a path through strong onsets with steady distances (Ellis, 2007).
	period := float64(lag)
	score, from := make([]float64, len(x)), make([]int, len(x))
	for i := range x {
		from[i] = -1
		top := 0.0
		for j := max(0, i-2*lag); j <= i-lag/2; j++ {
			d := math.Log(float64(i-j) / period)
			if s := score[j] - 100*d*d; s > top {
				top, from[i] = s, j
			}
		}
		score[i] = x[i] + top
	}
	end := len(x) - 1
	for i := max(0, len(x)-lag); i < len(x); i++ {
		if score[i] > score[end] {
			end = i
		}
	}
	for i := end; i >= 0; i = from[i] {
		out.Beats = append(out.Beats, round(o.t0+float64(i)*o.hop, 3))
	}
	slices.Reverse(out.Beats)
	// The slope of a line through the beats is finer than one frame.
	if n := float64(len(out.Beats)); n >= 4 {
		var sx, sy, sxx, sxy float64
		for i, b := range out.Beats {
			k := float64(i)
			sx, sy, sxx, sxy = sx+k, sy+b, sxx+k*k, sxy+k*b
		}
		out.BPM = round(60*(n*sxx-sx*sx)/(n*sxy-sx*sy), 1)
	} else {
		out.BPM = round(60/(period*o.hop), 1)
	}
	return out
}

// Chromagram is the strength of pitch classes over time.
type Chromagram struct {
	T0, Hop float64
	Tuning  float64 // semitones
	Frames  [][12]float64
}

// NewChromagram analyses a time range every 0.1 s.
func NewChromagram(ctx context.Context, p *media.PCM, t0, t1 float64) (*Chromagram, error) {
	n, hop := fftSize(p.Rate, 0.19), p.Rate/10
	hz := float64(p.Rate) / float64(n)
	c := &Chromagram{T0: t0, Hop: float64(hop) / float64(p.Rate)}
	c.Frames = make([][12]float64, max(1, int((t1-t0)/c.Hop)))
	type peak struct{ pitch, weight float64 }
	peaks := make([][]peak, len(c.Frames))
	err := frames(ctx, p, t0+c.Hop/2, len(peaks), hop, n, "blackman-harris", func(i int, pow []float64) {
		for k := max(2, int(55/hz)); k < min(len(pow)-1, int(2500/hz)); k++ {
			if pow[k] < 1e-9 || pow[k] < pow[k-1] || pow[k] <= pow[k+1] {
				continue
			}
			l, m, r := dsp.DB(pow[k-1]), dsp.DB(pow[k]), dsp.DB(pow[k+1])
			d := 0.0
			if q := l - 2*m + r; q < 0 {
				d = 0.5 * (l - r) / q
			}
			f := (float64(k) + d) * hz
			// High partials belong to lower notes, therefore they weigh less.
			w := math.Sqrt(pow[k]) / (1 + math.Pow(f/1000, 2))
			peaks[i] = append(peaks[i], peak{69 + 12*math.Log2(f/440), w})
		}
	})
	if err != nil {
		return nil, err
	}
	re, im := 0.0, 0.0
	for _, f := range peaks {
		for _, x := range f {
			re += x.weight * math.Cos(2*math.Pi*x.pitch)
			im += x.weight * math.Sin(2*math.Pi*x.pitch)
		}
	}
	c.Tuning = math.Atan2(im, re) / (2 * math.Pi)
	for i, f := range peaks {
		for _, x := range f {
			q := x.pitch - c.Tuning
			near := math.Round(q)
			c.Frames[i][((int(near)%12)+12)%12] += x.weight * math.Pow(math.Cos(math.Pi*(q-near)), 2)
		}
	}
	return c, nil
}

// mean over the frames of [t0, t1), scaled to a maximum of 1.
func (c *Chromagram) mean(t0, t1 float64) (out [12]float64, loud float64) {
	a := max(0, min(len(c.Frames)-1, int((t0-c.T0)/c.Hop)))
	b := max(a+1, min(len(c.Frames), int(math.Ceil((t1-c.T0)/c.Hop))))
	for _, f := range c.Frames[a:b] {
		for k, v := range f {
			out[k] += v / float64(b-a)
		}
	}
	loud = slices.Max(out[:])
	if loud > 0 {
		for k := range out {
			out[k] /= loud
		}
	}
	return out, loud
}

func correlation(a, b []float64) float64 {
	ma, mb, n := 0.0, 0.0, float64(len(a))
	for i := range a {
		ma += a[i] / n
		mb += b[i] / n
	}
	ab, aa, bb := 0.0, 0.0, 0.0
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
	}
	if aa*bb == 0 {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}

// chords labels beats, or half seconds without beats, with the best sequence of
// triads.
func (c *Chromagram) chords(beats []float64, t1 float64) []Chord {
	grid := []float64{c.T0}
	if len(beats) >= 4 {
		for _, b := range beats {
			if b > grid[len(grid)-1]+0.1 && b < t1-0.1 {
				grid = append(grid, b)
			}
		}
	} else {
		for t := c.T0 + 0.5; t < t1-0.1; t += 0.5 {
			grid = append(grid, t)
		}
	}
	grid = append(grid, t1)
	const states, none, stay = 25, 24, 0.15
	n := len(grid) - 1
	score, from := [states]float64{}, make([][states]int, n)
	loudest := 0.0
	for _, f := range c.Frames {
		loudest = max(loudest, slices.Max(f[:]))
	}
	for i := range n {
		m, loud := c.mean(grid[i], grid[i+1])
		norm := 0.0
		for _, v := range m {
			norm += v * v
		}
		best := 0
		for s := range states {
			if score[s] > score[best] {
				best = s
			}
		}
		var next [states]float64
		for s := range states {
			fit := 0.65 // what any chord must beat
			if s < none {
				third := 4
				if s >= 12 {
					third = 3
				}
				r := s % 12
				fit = 0
				if norm > 0 && loud > 0.003*loudest {
					fit = (m[r] + m[(r+third)%12] + m[(r+7)%12]) / math.Sqrt(3*norm)
				}
			}
			next[s], from[i][s] = score[s]+fit, s
			if v := score[best] - stay + fit; v > next[s] {
				next[s], from[i][s] = v, best
			}
		}
		score = next
	}
	s := 0
	for k := range states {
		if score[k] > score[s] {
			s = k
		}
	}
	path := make([]int, n)
	for i := n - 1; i >= 0; i-- {
		path[i] = s
		s = from[i][s]
	}
	out := []Chord{}
	for i, s := range path {
		name := "N"
		if s < none {
			name = Names[s%12]
			if s >= 12 {
				name += "m"
			}
		}
		if k := len(out); k > 0 && out[k-1].Name == name {
			out[k-1].T1 = round(grid[i+1], 3)
			continue
		}
		out = append(out, Chord{round(grid[i], 3), round(grid[i+1], 3), name})
	}
	return out
}
