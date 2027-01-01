package dsp

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
)

func TestFFTMatchesDFT(t *testing.T) {
	const n = 64
	x := make([]complex128, n)
	for i := range x {
		x[i] = complex(rand.NormFloat64(), rand.NormFloat64())
	}
	y := append([]complex128{}, x...)
	f := NewFFT(n)
	f.Forward(y)
	for k := range y {
		var s complex128
		for i := range x {
			s += x[i] * cmplx.Rect(1, -2*math.Pi*float64(k*i)/n)
		}
		if cmplx.Abs(s-y[k]) > 1e-9 {
			t.Fatalf("bin %d: %v != %v", k, y[k], s)
		}
	}
	f.Inverse(y)
	for i := range x {
		if cmplx.Abs(x[i]-y[i]) > 1e-9 {
			t.Fatal("inverse does not restore the signal")
		}
	}
}

func TestSpectrumFullScaleSineIsZeroDB(t *testing.T) {
	for _, w := range Windows {
		s := NewSpectrum(1024, w)
		x := make([]float32, 1024)
		for i := range x {
			x[i] = float32(math.Sin(2 * math.Pi * 100 * float64(i) / 1024))
		}
		p := make([]float64, s.Bins())
		s.Power(x, p)
		if d := DB(p[100]); math.Abs(d) > 0.01 {
			t.Errorf("%s: peak %f dB", w, d)
		}
		if d := DB(p[300]); d < -200 || d > -100 {
			t.Errorf("%s: leakage %f dB", w, d)
		}
	}
}

func gain(h []float64, rate int, f float64) float64 {
	var s complex128
	for i, v := range h {
		s += complex(v, 0) * cmplx.Rect(1, -2*math.Pi*f*float64(i)/float64(rate))
	}
	return 20 * math.Log10(cmplx.Abs(s)+1e-12)
}

func TestBandFilterResponse(t *testing.T) {
	h := BandFilter([]Range{{0, 250}, {2000, 24000}}, 48000, Taps(48000))
	for _, f := range []float64{50, 200, 2060, 10000, 23000} {
		if g := gain(h, 48000, f); math.Abs(g) > 0.05 {
			t.Errorf("pass band %v Hz: %v dB", f, g)
		}
	}
	for _, f := range []float64{300, 1000, 1940} {
		if g := gain(h, 48000, f); g > -70 {
			t.Errorf("stop band %v Hz: %v dB", f, g)
		}
	}
}

func TestConvolverMatchesDirect(t *testing.T) {
	h := []float64{0.5, -0.25, 1, 0.125, 0.3}
	c := NewConvolver(h)
	x := make([]complex128, c.Block*3)
	for i := range x {
		x[i] = complex(rand.Float64(), rand.Float64())
	}
	y := append([]complex128{}, x...)
	for i := 0; i < len(y); i += c.Block {
		c.Process(y[i : i+c.Block])
	}
	for i := range x {
		var s complex128
		for k, v := range h {
			if i >= k {
				s += complex(v, 0) * x[i-k]
			}
		}
		if cmplx.Abs(s-y[i]) > 1e-9 {
			t.Fatalf("sample %d differs", i)
		}
	}
}
