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

// Parallel runs f over [0, n) on all cores; mk builds per goroutine state.
func Parallel(ctx context.Context, n int, mk func() func(i int) error) error {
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

	err := Parallel(ctx, v.Cols, func() func(int) error {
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

// LinesAround is the number of bins to either side that a line is compared with.
const LinesAround = 20

// Lines turns a matrix of Spectrogram into levels above the median of the
// neighbouring frequencies at the same moment, dB. Wind, steps and the slope of
// the spectrum disappear, narrow lines stay, steady ones too. Levels are
// averaged over four windows where columns are shorter than that.
// web/static/scale.js mirrors it.
func Lines(ctx context.Context, m []byte, p *media.PCM, v View) ([]float32, error) {
	bins := v.NFFT/2 + 1
	flat, out := make([]float32, len(m)), make([]float32, len(m))
	err := Parallel(ctx, v.Cols, func() func(int) error {
		return func(c int) error {
			flatten(m[c*bins:(c+1)*bins], flat[c*bins:(c+1)*bins])
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	half := int(math.Round(2 * float64(v.NFFT) / float64(p.Rate) * float64(v.Cols) / (v.T1 - v.T0)))
	err = Parallel(ctx, bins, func() func(int) error {
		return func(k int) error {
			sum, n := 0.0, 0
			for c := range min(half, v.Cols) {
				sum += float64(flat[c*bins+k])
				n++
			}
			for c := range v.Cols {
				if in := c + half; in < v.Cols {
					sum += float64(flat[in*bins+k])
					n++
				}
				if gone := c - half - 1; gone >= 0 {
					sum -= float64(flat[gone*bins+k])
					n--
				}
				out[c*bins+k] = float32(sum / float64(n))
			}
			return nil
		}
	})
	return out, err
}

// flatten subtracts the running median from quantised levels, in dB.
func flatten(q []byte, out []float32) {
	var count [257]int
	n, mid, below := 0, 0, 0 // below counts values less than mid
	add := func(v byte, d int) {
		count[v] += d
		n += d
		if int(v) < mid {
			below += d
		}
	}
	for k := range min(LinesAround, len(q)) {
		add(q[k], 1)
	}
	for k, v := range q {
		if in := k + LinesAround; in < len(q) {
			add(q[in], 1)
		}
		if gone := k - LinesAround - 1; gone >= 0 {
			add(q[gone], -1)
		}
		for below > n/2 {
			mid--
			below -= count[mid]
		}
		for below+count[mid] <= n/2 {
			below += count[mid]
			mid++
		}
		out[k] = float32((float64(v) - float64(mid)) / QScale)
	}
}

// Waveform returns min, max and RMS per column.
func Waveform(ctx context.Context, p *media.PCM, v View) ([]float32, error) {
	out := make([]float32, 3*v.Cols)
	start := v.T0 * float64(p.Rate)
	step := (v.T1 - v.T0) * float64(p.Rate) / float64(v.Cols)
	err := Parallel(ctx, v.Cols, func() func(int) error {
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
