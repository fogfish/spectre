package dsp

import "math"

// Range is a frequency interval in Hz.
type Range struct{ Lo, Hi float64 }

// Taps returns the FIR length for a sample rate. It keeps the transition
// width near 35 Hz at any rate. web/static/filter.js mirrors this function.
func Taps(rate int) int {
	n := 8192
	for r := 50000; r < rate; r *= 2 {
		n *= 2
	}
	return n - 1
}

// BandFilter designs a linear phase FIR that passes the given disjoint ranges
// and rejects everything else (Blackman windowed sinc, -74 dB stop band).
func BandFilter(pass []Range, rate, taps int) []float64 {
	h := make([]float64, taps)
	mid := (taps - 1) / 2
	nyq := float64(rate) / 2
	for _, p := range pass {
		lo, hi := math.Max(0, p.Lo), math.Min(nyq, p.Hi)
		if hi <= lo {
			continue
		}
		a, b := math.Pi*lo/nyq, math.Pi*hi/nyq
		h[mid] += (b - a) / math.Pi
		for i := 1; i <= mid; i++ {
			v := (math.Sin(b*float64(i)) - math.Sin(a*float64(i))) / (math.Pi * float64(i))
			h[mid-i] += v
			h[mid+i] += v
		}
	}
	for i := range h {
		x := 2 * math.Pi * float64(i+1) / float64(taps+1)
		h[i] *= 0.42 - 0.5*math.Cos(x) + 0.08*math.Cos(2*x)
	}
	return h
}

// Convolver applies a real FIR to a stereo stream with overlap-save. Left and
// right travel as the real and imaginary part of one complex signal.
type Convolver struct {
	Block int // samples consumed per call to Process
	fft   *FFT
	h     []complex128
	hist  []complex128
	buf   []complex128
}

// NewConvolver prepares convolution with h.
func NewConvolver(h []float64) *Convolver {
	n := 4
	for n < 4*len(h) {
		n *= 2
	}
	c := &Convolver{Block: n - len(h) + 1, fft: NewFFT(n), h: make([]complex128, n),
		hist: make([]complex128, len(h)-1), buf: make([]complex128, n)}
	for i, v := range h {
		c.h[i] = complex(v, 0)
	}
	c.fft.Forward(c.h)
	return c
}

// Process filters exactly Block samples in place.
func (c *Convolver) Process(x []complex128) {
	copy(c.buf, c.hist)
	copy(c.buf[len(c.hist):], x)
	copy(c.hist, c.buf[c.Block:])
	c.fft.Forward(c.buf)
	for i := range c.buf {
		c.buf[i] *= c.h[i]
	}
	c.fft.Inverse(c.buf)
	copy(x, c.buf[len(c.hist):])
}
