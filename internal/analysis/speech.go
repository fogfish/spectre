package analysis

import (
	"context"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

const (
	voiceLow   = 70.0  // Hz, the lowest pitch of speech
	voiceHigh  = 350.0 // Hz
	voiceNear  = 0.2   // the pitch may differ this much from the harmonic series
	voiceHop   = 0.01  // seconds
	voiceClear = 0.6   // periodicity of a voiced moment, 0..1
	glideLeast = 8.0   // semitones per second
)

// voice describes how the pitch of a passage moves from syllable to syllable.
type voice struct {
	pitch  float64 // median, Hz
	voiced float64 // share of time with a clear pitch
	glide  float64 // share of the voiced time when the pitch glides quickly
	rate   float64 // voiced stretches per second
}

// speech tells a voice from a motor of the same pitch. The harmonic series of
// a motor lasts and its pitch changes slowly. A voice bends its pitch within
// every syllable and stops at consonants and pauses.
func (v voice) speech() bool {
	return v.voiced > 0.3 && v.glide > 0.35 && v.rate > 0.8
}

// spoken tells that the harmonic series of a finding is the voice of a person.
// The voice must have the pitch of the series: speech over the sound of a
// slower or faster motor does not hide the motor.
func (tr *track) spoken(ctx context.Context, p *media.PCM, f Finding) (bool, error) {
	a, b := int(math.Round(f.T0/tr.dt)), int(math.Round(f.T1/tr.dt))
	series := median(tr.f[a:min(b, len(tr.f))])
	if series < voiceLow {
		return false, nil
	}
	v, err := voiceOf(ctx, p, f.T0, f.T1)
	return v.speech() && math.Abs(v.pitch/series-1) < voiceNear, err
}

// voiceOf follows the pitch from t0 to t1 in windows short enough for a
// syllable; harmonicTrack averages over several of them.
func voiceOf(ctx context.Context, p *media.PCM, t0, t1 float64) (voice, error) {
	n := fftSize(p.Rate, 0.045)
	frames := int((t1 - t0) / voiceHop)
	if frames < 1 {
		return voice{}, nil
	}
	pitch := make([]float64, frames) // 0 if not voiced
	lo, hi := int(float64(p.Rate)/voiceHigh), int(float64(p.Rate)/voiceLow)
	err := Parallel(ctx, frames, func() func(int) error {
		rd, fft := p.NewReader(), dsp.NewFFT(2*n)
		raw, mono := make([]float32, n*p.Channels), make([]float32, n)
		win, x := dsp.Window("hann", n), make([]complex128, 2*n)
		// Autocorrelation of the window itself, to undo its taper.
		taper := make([]float64, hi+2)
		for i, w := range win {
			x[i] = complex(w, 0)
		}
		correlate(fft, x, p.Rate, false)
		for i := range taper {
			taper[i] = real(x[i]) / real(x[0])
		}
		return func(t int) error {
			at := t0 + (float64(t)+0.5)*voiceHop
			if err := rd.Interleaved(int64(at*float64(p.Rate))-int64(n/2), raw); err != nil {
				return err
			}
			media.Mix(raw, p.Channels, "mix", mono)
			clear(x)
			for i, v := range mono {
				x[i] = complex(float64(v)*win[i], 0)
			}
			correlate(fft, x, p.Rate, true)
			if real(x[0]) <= 0 {
				return nil
			}
			ac := func(i int) float64 { return real(x[i]) / real(x[0]) / taper[i] }
			best, top := 0, 0.0
			for i := lo; i <= hi; i++ {
				// A slight preference for short periods avoids the octave below.
				if v := ac(i) - 0.1*float64(i)/float64(hi); v > top && ac(i) >= ac(i-1) && ac(i) >= ac(i+1) {
					best, top = i, v
				}
			}
			if best > 0 && ac(best) > voiceClear {
				a, b, c := ac(best-1), ac(best), ac(best+1)
				d := 0.0
				if q := a - 2*b + c; q < 0 {
					d = 0.5 * (a - c) / q
				}
				pitch[t] = float64(p.Rate) / (float64(best) + d)
			}
			return nil
		}
	})
	if err != nil {
		return voice{}, err
	}
	return describeVoice(pitch), nil
}

// correlate replaces a zero-padded signal by its autocorrelation, limited to
// the band where the first harmonics of a voice are.
func correlate(fft *dsp.FFT, x []complex128, rate int, band bool) {
	fft.Forward(x)
	hz := float64(rate) / float64(len(x))
	for i := range x {
		f := float64(min(i, len(x)-i)) * hz
		if band && (f < 100 || f > 1000) {
			x[i] = 0
			continue
		}
		re, im := real(x[i]), imag(x[i])
		x[i] = complex(re*re+im*im, 0)
	}
	fft.Inverse(x)
}

func describeVoice(pitch []float64) voice {
	const (
		span  = 4    // frames to either side for the slope
		jump  = 0.06 // more between frames is not the same voice
		short = 6    // frames
	)
	var all []float64
	glides, count, stretches := 0, 0, 0
	for a := 0; a < len(pitch); {
		b := a + 1
		for b < len(pitch) && pitch[a] > 0 && pitch[b] > 0 && math.Abs(pitch[b]/pitch[b-1]-1) < jump {
			b++
		}
		if pitch[a] > 0 && b-a >= short {
			stretches++
			all = append(all, pitch[a:b]...)
			for i := a; i < b; i++ {
				l, r := max(a, i-span), min(b-1, i+span)
				slope := 12 * math.Log2(pitch[r]/pitch[l]) / (float64(r-l) * voiceHop)
				count++
				if math.Abs(slope) > glideLeast {
					glides++
				}
			}
		}
		a = b
	}
	if count == 0 {
		return voice{}
	}
	slices.Sort(all)
	return voice{
		pitch:  all[len(all)/2],
		voiced: float64(count) / float64(len(pitch)),
		glide:  float64(glides) / float64(count),
		rate:   float64(stretches) / (float64(len(pitch)) * voiceHop),
	}
}
