// Package dsp implements the signal processing primitives used by spectre.
package dsp

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// FFT is a radix-2 complex transform of fixed size. It is immutable after
// construction and therefore safe for concurrent use.
type FFT struct {
	n   int
	rev []int
	tw  []complex128
}

// NewFFT creates a transform; n must be a power of two.
func NewFFT(n int) *FFT {
	if n < 2 || n&(n-1) != 0 {
		panic("dsp: FFT size must be a power of two")
	}
	f := &FFT{n: n, rev: make([]int, n), tw: make([]complex128, n/2)}
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range f.rev {
		f.rev[i] = int(bits.Reverse64(uint64(i)) >> shift)
	}
	for i := range f.tw {
		f.tw[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(n))
	}
	return f
}

// Forward transforms x in place.
func (f *FFT) Forward(x []complex128) {
	for i, j := range f.rev {
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= f.n; size <<= 1 {
		half, step := size>>1, f.n/size
		for s := 0; s < f.n; s += size {
			a, b := x[s:s+half], x[s+half:s+size]
			for k := range a {
				t := b[k] * f.tw[k*step]
				b[k] = a[k] - t
				a[k] += t
			}
		}
	}
}

// Inverse transforms x in place, including the 1/n scale.
func (f *FFT) Inverse(x []complex128) {
	for i := range x {
		x[i] = cmplx.Conj(x[i])
	}
	f.Forward(x)
	s := complex(1/float64(f.n), 0)
	for i := range x {
		x[i] = cmplx.Conj(x[i]) * s
	}
}

// Spectrum computes windowed power spectra of real frames. It owns scratch
// buffers: use one instance per goroutine.
type Spectrum struct {
	N     int
	win   []float64
	scale float64
	fft   *FFT
	tw    []complex128
	z     []complex128
}

// NewSpectrum creates an analyser for frames of n samples.
func NewSpectrum(n int, window string) *Spectrum {
	s := &Spectrum{N: n, win: Window(window, n), fft: NewFFT(n / 2),
		tw: make([]complex128, n/2+1), z: make([]complex128, n/2)}
	sum := 0.0
	for _, w := range s.win {
		sum += w
	}
	// A full scale sine reads 0 dBFS.
	s.scale = 4 / (sum * sum)
	for k := range s.tw {
		s.tw[k] = cmplx.Rect(1, -2*math.Pi*float64(k)/float64(n))
	}
	return s
}

// Bins is the number of frequency bins, DC to Nyquist inclusive.
func (s *Spectrum) Bins() int { return s.N/2 + 1 }

// Power writes the power per bin of frame x into out.
func (s *Spectrum) Power(x []float32, out []float64) {
	m := s.N / 2
	for i := range s.z {
		s.z[i] = complex(float64(x[2*i])*s.win[2*i], float64(x[2*i+1])*s.win[2*i+1])
	}
	s.fft.Forward(s.z)
	for k := 0; k <= m; k++ {
		a, b := s.z[k%m], cmplx.Conj(s.z[(m-k)%m])
		v := (a+b)/2 + complex(0, -0.5)*s.tw[k]*(a-b)
		out[k] = (real(v)*real(v) + imag(v)*imag(v)) * s.scale
	}
	// DC and Nyquist have no mirrored bin.
	out[0] /= 4
	out[m] /= 4
}

// DB converts power to decibel with a floor of -200 dB.
func DB(p float64) float64 {
	if p < 1e-20 {
		return -200
	}
	return 10 * math.Log10(p)
}
