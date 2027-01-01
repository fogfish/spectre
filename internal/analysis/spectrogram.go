// Package analysis turns decoded audio into spectrograms, waveforms and
// findings.
package analysis

import (
	"context"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// Quantisation of level to a byte: q = (dB + QFloor) * QScale.
const (
	QFloor = 140.0
	QScale = 1.7
)

// View is a request for a spectrogram or waveform.
type View struct {
	T0, T1  float64
	Cols    int
	NFFT    int
	Window  string
	Channel string
}

// parallel runs f over [0, n) on all cores; mk builds per goroutine state.
func parallel(ctx context.Context, n int, mk func() func(i int) error) error {
	var (
		next atomic.Int64
		wg   sync.WaitGroup
		once sync.Once
		fail error
	)
	for range min(runtime.GOMAXPROCS(0), max(n, 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := mk()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				err := ctx.Err()
				if err == nil {
					err = f(i)
				}
				if err != nil {
					once.Do(func() { fail = err })
					next.Store(int64(n))
					return
				}
			}
		}()
	}
	wg.Wait()
	return fail
}

// Spectrogram computes a column-major matrix Cols x (NFFT/2+1) of quantised
// levels. Each column keeps the peak level of every frame it covers: short
// events stay visible at any zoom.
func Spectrogram(ctx context.Context, p *media.PCM, v View) ([]byte, error) {
	bins := v.NFFT/2 + 1
	out := make([]byte, v.Cols*bins)
	rate := float64(p.Rate)
	step := (v.T1 - v.T0) * rate / float64(v.Cols)
	frames := max(1, int(math.Ceil(step/float64(v.NFFT/2))))
	hop := step / float64(frames)

	err := parallel(ctx, v.Cols, func() func(int) error {
		sp := dsp.NewSpectrum(v.NFFT, v.Window)
		rd := p.NewReader()
		pow, peak := make([]float64, bins), make([]float64, bins)
		mono := make([]float32, v.NFFT)
		raw := make([]float32, v.NFFT*p.Channels)
		return func(c int) error {
			clear(peak)
			for i := range frames {
				if i&63 == 63 && ctx.Err() != nil {
					return ctx.Err()
				}
				at := v.T0*rate + float64(c)*step + (float64(i)+0.5)*hop
				if err := rd.Interleaved(int64(math.Round(at))-int64(v.NFFT/2), raw); err != nil {
					return err
				}
				media.Mix(raw, p.Channels, v.Channel, mono)
				sp.Power(mono, pow)
				for k, x := range pow {
					if x > peak[k] {
						peak[k] = x
					}
				}
			}
			for k, x := range peak {
				out[c*bins+k] = byte(max(0, min(255, math.Round((dsp.DB(x)+QFloor)*QScale))))
			}
			return nil
		}
	})
	return out, err
}

// Waveform returns min, max and RMS per column.
func Waveform(ctx context.Context, p *media.PCM, v View) ([]float32, error) {
	out := make([]float32, 3*v.Cols)
	start := v.T0 * float64(p.Rate)
	step := (v.T1 - v.T0) * float64(p.Rate) / float64(v.Cols)
	err := parallel(ctx, v.Cols, func() func(int) error {
		rd := p.NewReader()
		const block = 1 << 15
		raw, mono := make([]float32, block*p.Channels), make([]float32, block)
		return func(c int) error {
			a := int64(math.Floor(start + float64(c)*step))
			b := max(a+1, int64(math.Floor(start+float64(c+1)*step)))
			// One sample overlap keeps the drawn line continuous.
			b++
			lo, hi, sum := float32(math.Inf(1)), float32(math.Inf(-1)), 0.0
			for at := a; at < b; at += block {
				if err := ctx.Err(); err != nil {
					return err
				}
				n := int(min(block, b-at))
				if err := rd.Interleaved(at, raw[:n*p.Channels]); err != nil {
					return err
				}
				media.Mix(raw[:n*p.Channels], p.Channels, v.Channel, mono[:n])
				for _, x := range mono[:n] {
					lo, hi = min(lo, x), max(hi, x)
					sum += float64(x) * float64(x)
				}
			}
			out[3*c], out[3*c+1], out[3*c+2] = lo, hi, float32(math.Sqrt(sum/float64(b-a)))
			return nil
		}
	})
	return out, err
}
