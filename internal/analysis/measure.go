package analysis

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Defects runs only the time domain detectors. Findings are not limited in
// number.
func Defects(ctx context.Context, p *media.PCM, sensitivity float64) ([]Finding, error) {
	td, err := timeDomain(ctx, p, math.Pow(2, 1-2*sensitivity), func(float64) {})
	if err != nil {
		return nil, err
	}
	return td.findings, nil
}

// Average is the spectrum of a time range. Levels are dBFS of a sine.
type Average struct {
	Hz     float64   `json:"hz"` // distance of bins
	Frames int       `json:"frames"`
	Mean   []float64 `json:"mean"`   // average power
	Max    []float64 `json:"max"`    // highest level
	Median []float64 `json:"median"` // level exceeded half of the time
}

// Spectrum averages all half overlapped frames of the range (Welch). The
// median uses at most 1024 of them.
func Spectrum(ctx context.Context, p *media.PCM, v View) (*Average, error) {
	bins, rate := v.NFFT/2+1, float64(p.Rate)
	from, to := int64(v.T0*rate), min(int64(v.T1*rate), p.Frames)
	n := int64(v.NFFT)
	count := int(max(1, (to-from-n)/(n/2)+1))
	first := from
	if to-from < n { // a short range is centred in one frame
		first = (from+to)/2 - n/2
	}
	every := max(1, (count+1023)/1024)
	picked := make([][]float32, (count+every-1)/every)
	type acc struct{ sum, top []float64 }
	const chunk = 64
	parts := make([]acc, (count+chunk-1)/chunk)
	err := Parallel(ctx, len(parts), func() func(int) error {
		sp, rd := dsp.NewSpectrum(v.NFFT, v.Window), p.NewReader()
		raw, mono, pow := make([]float32, v.NFFT*p.Channels), make([]float32, v.NFFT), make([]float64, bins)
		return func(c int) error {
			a := acc{make([]float64, bins), make([]float64, bins)}
			for i := c * chunk; i < min(count, (c+1)*chunk); i++ {
				if err := rd.Interleaved(first+int64(i)*(n/2), raw); err != nil {
					return err
				}
				media.Mix(raw, p.Channels, v.Channel, mono)
				sp.Power(mono, pow)
				for k, x := range pow {
					a.sum[k] += x
					a.top[k] = max(a.top[k], x)
				}
				if i%every == 0 {
					row := make([]float32, bins)
					for k, x := range pow {
						row[k] = float32(x)
					}
					picked[i/every] = row
				}
			}
			parts[c] = a
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	out := &Average{Hz: rate / float64(v.NFFT), Frames: count,
		Mean: make([]float64, bins), Max: make([]float64, bins), Median: make([]float64, bins)}
	for _, a := range parts {
		for k := range bins {
			out.Mean[k] += a.sum[k]
			out.Max[k] = max(out.Max[k], a.top[k])
		}
	}
	round := func(x float64) float64 { return math.Round(100*dsp.DB(x)) / 100 }
	err = Parallel(ctx, bins, func() func(int) error {
		col := make([]float32, len(picked))
		return func(k int) error {
			for i := range picked {
				col[i] = picked[i][k]
			}
			slices.Sort(col)
			out.Median[k] = round(float64(col[len(col)/2]))
			out.Mean[k], out.Max[k] = round(out.Mean[k]/float64(count)), round(out.Max[k])
			return nil
		}
	})
	return out, err
}

// MainsPoint is the mains frequency at a moment.
type MainsPoint struct {
	T   float64 `json:"t"`
	Hz  float64 `json:"hz"`
	SNR float64 `json:"snr"` // dB above other frequencies within 1 Hz
}

// MainsTrack is the electric network frequency over time.
type MainsTrack struct {
	Nominal float64      `json:"nominal"`
	Points  []MainsPoint `json:"points"`
}

// At interpolates the track.
func (m *MainsTrack) At(t float64) float64 {
	p := m.Points
	i, _ := slices.BinarySearchFunc(p, t, func(a MainsPoint, t float64) int { return cmp.Compare(a.T, t) })
	switch {
	case i == 0:
		return p[0].Hz
	case i == len(p):
		return p[i-1].Hz
	}
	a, b := p[i-1], p[i]
	return a.Hz + (b.Hz-a.Hz)*(t-a.T)/(b.T-a.T)
}

// Mains follows the mains frequency within 1 Hz of its nominal value in
// windows of 8 s, using five harmonics. Nominal 0 chooses between 50 and 60 Hz.
func Mains(ctx context.Context, p *media.PCM, nominal float64) (*MainsTrack, error) {
	if nominal == 0 {
		a, err := Mains(ctx, p, 50)
		if err != nil {
			return nil, err
		}
		b, err := Mains(ctx, p, 60)
		if err != nil {
			return nil, err
		}
		snr := func(m *MainsTrack) float64 {
			v := []float64{}
			for _, x := range m.Points {
				v = append(v, x.SNR)
			}
			return median(v)
		}
		if snr(b) > snr(a) {
			return b, nil
		}
		return a, nil
	}
	base, err := MainsBase(ctx, p, nominal)
	if err != nil {
		return nil, err
	}
	const harmonics, fs = MainsHarmonics, MainsRate
	count := len(base)
	size := min(8*fs, count)
	long := dsp.Window("hann", size)
	const grid = 50 // steps of 0.02 Hz on each side
	points := max(1, (count-size)/fs+1)
	out := &MainsTrack{Nominal: nominal, Points: make([]MainsPoint, points)}
	err = Parallel(ctx, points, func() func(int) error {
		s := make([]float64, 2*grid+1)
		return func(i int) error {
			part := base[i*fs : i*fs+size]
			for g := range s {
				s[g] = 0
				d := float64(g-grid) * 0.02
				for h := range harmonics {
					o, step := complex(1, 0), cmplx.Rect(1, -2*math.Pi*d*float64(h+1)/fs)
					var x complex128
					for k, w := range long {
						x += part[k][h] * complex(w, 0) * o
						o *= step
					}
					s[g] += real(x)*real(x) + imag(x)*imag(x)
				}
			}
			best := 0
			for g := range s {
				if s[g] > s[best] {
					best = g
				}
			}
			d := 0.0
			if best > 0 && best < 2*grid {
				l, c, r := dsp.DB(s[best-1]), dsp.DB(s[best]), dsp.DB(s[best+1])
				if q := l - 2*c + r; q < 0 {
					d = 0.5 * (l - r) / q
				}
			}
			out.Points[i] = MainsPoint{T: (float64(i*fs) + float64(size)/2) / fs,
				Hz:  math.Round(1e4*(nominal+(float64(best-grid)+d)*0.02)) / 1e4,
				SNR: math.Round(10*(dsp.DB(s[best])-dsp.DB(median(s)))) / 10}
			return nil
		}
	})
	return out, err
}

// Match is a place similar to the pattern.
type Match struct {
	Finding
	Score float64 `json:"score"` // correlation, up to 1
	Gain  float64 `json:"gain"`  // level relative to the pattern, dB
}

// Similar searches the recording for the sound inside of a time-frequency
// region. Patterns of level above the background are correlated, hence the
// loudness does not matter.
func Similar(ctx context.Context, p *media.PCM, v View, f0, f1, threshold float64) ([]Match, error) {
	rate, dur := float64(p.Rate), v.T1-v.T0
	n := fftSize(p.Rate, 0.043)
	for n > 256 && float64(n)/rate > dur {
		n /= 2
	}
	const maxBands = 48
	hz := rate / float64(n)
	lo, hi := max(1, int(math.Round(f0/hz))), min(n/2, int(math.Round(f1/hz)))
	if hi < lo {
		return nil, errors.New("the frequency range is empty")
	}
	for hi-lo < 3 && (lo > 1 || hi < n/2) { // one bin has no shape
		lo, hi = max(1, lo-1), min(n/2, hi+1)
	}
	bands := min(maxBands, hi-lo+1)
	edge := func(b int) int { return lo + b*(hi-lo+1)/bands }
	hop := max(n/4, int(dur*rate/64))
	size := max(3, int(math.Round(dur*rate/float64(hop))))
	frames := int(p.Frames/int64(hop)) + 1
	if frames > 4_000_000/bands*16 || size > frames {
		return nil, errors.New("the pattern does not fit the recording")
	}
	lv := make([]float32, frames*bands)
	err := Parallel(ctx, frames, func() func(int) error {
		sp, rd := dsp.NewSpectrum(n, "hann"), p.NewReader()
		raw, mono, pow := make([]float32, n*p.Channels), make([]float32, n), make([]float64, n/2+1)
		return func(i int) error {
			if err := rd.Interleaved(int64(i)*int64(hop)-int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, v.Channel, mono)
			sp.Power(mono, pow)
			for b := range bands {
				s := 0.0
				for _, x := range pow[edge(b):edge(b+1)] {
					s += x
				}
				lv[i*bands+b] = float32(max(dsp.DB(s), -140))
			}
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	col := make([]float32, frames)
	for b := range bands {
		for i := range frames {
			col[i] = lv[i*bands+b]
		}
		slices.Sort(col)
		// Noise exceeds its median by less than 6 dB most of the time.
		floor := col[frames/2] + 6
		for i := range frames {
			lv[i*bands+b] = max(0, lv[i*bands+b]-floor)
		}
	}
	at := min(int(math.Round(v.T0*rate/float64(hop))), frames-size)
	pat := slices.Clone(lv[at*bands : (at+size)*bands])
	norm := func(x []float32) (mean, dev float64) {
		for _, a := range x {
			mean += float64(a)
		}
		mean /= float64(len(x))
		for _, a := range x {
			dev += (float64(a) - mean) * (float64(a) - mean)
		}
		return mean, math.Sqrt(dev)
	}
	pm, pd := norm(pat)
	if pm < 0.5 {
		return nil, errors.New("the selection does not stand out of the background")
	}
	score, gain := make([]float64, frames-size+1), make([]float64, frames-size+1)
	err = Parallel(ctx, len(score), func() func(int) error {
		return func(i int) error {
			x := lv[i*bands : (i+size)*bands]
			m, d := norm(x)
			if d < 1e-9 || pd < 1e-9 {
				return nil
			}
			s := 0.0
			for k, a := range pat {
				s += float64(a) * float64(x[k])
			}
			score[i] = (s - float64(len(x))*pm*m) / (pd * d)
			gain[i] = m - pm
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	order := make([]int, 0)
	for i, s := range score {
		if s >= threshold && abs(i-at) >= size/2 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(score[b], score[a]) })
	out, taken := []Match{}, make([]bool, len(score)+size)
	for _, i := range order {
		if taken[i] {
			continue
		}
		for k := max(0, i-size/2); k <= i+size/2; k++ {
			taken[k] = true
		}
		t := float64(i) * float64(hop) / rate
		out = append(out, Match{Score: math.Round(100*score[i]) / 100, Gain: math.Round(10*gain[i]) / 10,
			Finding: Finding{Kind: "similar", Title: "Similar sound", Severity: 0.5 * score[i],
				Detail: fmt.Sprintf("Correlation %.2f with the selection at %.2f s", score[i], v.T0),
				T0:     t, T1: min(t+dur, p.Duration()), F0: f0, F1: f1}})
		if len(out) == 200 {
			break
		}
	}
	return out, nil
}

func abs(x int) int { return max(x, -x) }

// PeakBias is how far the median peak of n independent values of Gaussian
// noise power exceeds their median, dB. web/static/scale.js mirrors it.
func PeakBias(n float64) float64 {
	return 10 * math.Log10(-math.Log(1-math.Pow(2, -1/max(n, 1)))/math.Ln2)
}

// Sampling of MainsBase.
const (
	MainsHarmonics = 5
	MainsRate      = 25 // Hz
)

// MainsBase shifts each harmonic of the nominal mains frequency to 0 Hz and
// decimates it to MainsRate. Values are complex amplitudes.
func MainsBase(ctx context.Context, p *media.PCM, nominal float64) ([][MainsHarmonics]complex128, error) {
	const harmonics, fs = MainsHarmonics, MainsRate
	rate := float64(p.Rate)
	hop := p.Rate / fs
	count := int(p.Frames / int64(max(hop, 1)))
	if hop < 2 || count < fs {
		return nil, errors.New("the recording is too short to measure the mains frequency")
	}
	win := dsp.Window("hann", 2*hop)
	base := make([][harmonics]complex128, count)
	err := Parallel(ctx, count, func() func(int) error {
		rd := p.NewReader()
		raw, mono := make([]float32, 2*hop*p.Channels), make([]float32, 2*hop)
		return func(i int) error {
			at := int64(i) * int64(hop)
			if err := rd.Interleaved(at, raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			for h := range harmonics {
				f := nominal * float64(h+1) / rate
				if f > 0.45 {
					continue
				}
				_, ph := math.Modf(f * float64(at))
				o, step := cmplx.Rect(1, -2*math.Pi*ph), cmplx.Rect(1, -2*math.Pi*f)
				var s complex128
				for k, w := range win {
					s += complex(w*float64(mono[k]), 0) * o
					o *= step
				}
				base[i][h] = s / complex(float64(hop), 0)
			}
			return nil
		}
	})
	return base, err
}
