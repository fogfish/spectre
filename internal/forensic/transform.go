package forensic

import (
	"math"
	"math/cmplx"

	"github.com/fogfish/spectre/internal/dsp"
)

// transform is the time to frequency mapping of a codec. Frames start every
// hop samples; size samples are needed for one frame.
type transform struct {
	name      string
	hop, size int
	// Offsets that differ by phase share work if they are computed in a row.
	phase int
	// make returns a function that transforms frames starting at
	// x[offset+i*hop]. x must not change while the function is in use.
	make func() func(x []float64, offset, frames int, out [][]float64)
}

// mdct computes transforms of two real frames with one complex FFT.
type mdct struct {
	n        int
	win      []float64
	fft      *dsp.FFT
	pre, pst []complex128
	z        []complex128
}

func newMDCT(win []float64) *mdct {
	n := len(win)
	m := &mdct{n: n, win: win, fft: dsp.NewFFT(n), pre: make([]complex128, n), pst: make([]complex128, n/2), z: make([]complex128, n)}
	n0 := (float64(n)/2 + 1) / 2
	// Orthonormal scale: the level of white noise is kept.
	scale := math.Sqrt(4/float64(n)) / 2
	for i := range m.pre {
		m.pre[i] = cmplx.Rect(win[i], -math.Pi*float64(i)/float64(n))
	}
	for k := range m.pst {
		m.pst[k] = cmplx.Rect(scale, -2*math.Pi*n0*(float64(k)+0.5)/float64(n))
	}
	return m
}

func (m *mdct) two(a, b []float64, x, y []float64) {
	for i := range m.z {
		m.z[i] = complex(a[i], b[i]) * m.pre[i]
	}
	m.fft.Forward(m.z)
	for k := range x {
		v := m.z[k]*m.pst[k] + m.z[m.n-1-k]*cmplx.Conj(m.pst[k])
		x[k], y[k] = real(v), imag(v)
	}
}

func windowed(name string, win []float64) transform {
	n := len(win)
	return transform{name, n / 2, n, 1, func() func([]float64, int, int, [][]float64) {
		m, spare := newMDCT(win), make([]float64, n/2)
		return func(x []float64, offset, frames int, out [][]float64) {
			for i := 0; i < frames; i += 2 {
				a, b, y := x[offset+i*n/2:], x[offset+i*n/2:], spare
				if i+1 < frames {
					b, y = x[offset+(i+1)*n/2:], out[i+1]
				}
				m.two(a, b, out[i], y)
			}
		}
	}}
}

func sineWindow(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = math.Sin(math.Pi * (float64(i) + 0.5) / float64(n))
	}
	return w
}

func vorbisWindow(n int) []float64 {
	w := sineWindow(n)
	for i, v := range w {
		w[i] = math.Sin(math.Pi / 2 * v * v)
	}
	return w
}

// kbdWindow is the Kaiser-Bessel derived window of AAC.
func kbdWindow(n int, alpha float64) []float64 {
	bessel := func(x float64) float64 {
		s, t := 1.0, 1.0
		for k := 1.0; k < 60; k++ {
			t *= x * x / 4 / (k * k)
			s += t
		}
		return s
	}
	half := n / 2
	sum, acc := 0.0, make([]float64, half+1)
	for i := range acc {
		r := 4*float64(i)/float64(n) - 1
		sum += bessel(math.Pi * alpha * math.Sqrt(max(0, 1-r*r)))
		acc[i] = sum
	}
	w := make([]float64, n)
	for i := range half {
		w[i] = math.Sqrt(acc[i] / sum)
		w[n-1-i] = w[i]
	}
	return w
}

// prototype is the first half of the synthesis window of ISO 11172-3 in units
// of 2^-16; the second half mirrors it.
var prototype = [...]int{
	0, -1, -1, -1, -1, -1, -1, -2, -2, -2, -2, -3, -3, -4, -4, -5,
	-5, -6, -7, -7, -8, -9, -10, -11, -13, -14, -16, -17, -19, -21, -24, -26,
	-29, -31, -35, -38, -41, -45, -49, -53, -58, -63, -68, -73, -79, -85, -91, -97,
	-104, -111, -117, -125, -132, -139, -147, -154, -161, -169, -176, -183, -190, -196, -202, -208,
	213, 218, 222, 225, 227, 228, 228, 227, 224, 221, 215, 208, 200, 189, 177, 163,
	146, 127, 106, 83, 57, 29, -2, -36, -72, -111, -153, -197, -244, -294, -347, -401,
	-459, -519, -581, -645, -711, -779, -848, -919, -991, -1064, -1137, -1210, -1283, -1356, -1428, -1498,
	-1567, -1634, -1698, -1759, -1817, -1870, -1919, -1962, -2001, -2032, -2057, -2075, -2085, -2087, -2080, -2063,
	2037, 2000, 1952, 1893, 1822, 1739, 1644, 1535, 1414, 1280, 1131, 970, 794, 605, 402, 185,
	-45, -288, -545, -814, -1095, -1388, -1692, -2006, -2330, -2663, -3004, -3351, -3705, -4063, -4425, -4788,
	-5153, -5517, -5879, -6237, -6589, -6935, -7271, -7597, -7910, -8209, -8491, -8755, -8998, -9219, -9416, -9585,
	-9727, -9838, -9916, -9959, -9966, -9935, -9863, -9750, -9592, -9389, -9139, -8840, -8492, -8092, -7640, -7134,
	6574, 5959, 5288, 4561, 3776, 2935, 2037, 1082, 70, -998, -2122, -3300, -4533, -5818, -7154, -8540,
	-9975, -11455, -12980, -14548, -16155, -17799, -19478, -21189, -22929, -24694, -26482, -28289, -30112, -31947, -33791, -35640,
	-37489, -39336, -41176, -43006, -44821, -46617, -48390, -50137, -51853, -53534, -55178, -56778, -58333, -59838, -61289, -62684,
	-64019, -65290, -66494, -67629, -68692, -69679, -70590, -71420, -72169, -72835, -73415, -73908, -74313, -74630, -74856, -74992,
	75038,
}

// lowpass is the smooth prototype filter of the polyphase filter bank, scaled
// to keep the level of white noise. The table changes sign every 64 taps.
func lowpass() [512]float64 {
	var h [512]float64
	sum := 0.0
	for i := range 257 {
		v := float64(prototype[i]) / 65536
		if i/64%2 == 1 {
			v = -v
		}
		h[i] = v
		if i > 0 {
			h[512-i] = v
		}
	}
	for _, v := range h {
		sum += v * v
	}
	for i := range h {
		h[i] *= math.Sqrt(2 / sum)
	}
	return h
}

// mp3 is the hybrid filter bank of MPEG-1 layer III with long blocks.
func mp3() transform {
	h := lowpass()
	var long [18][36]float64
	for k := range 18 {
		for i := range 36 {
			long[k][i] = math.Sin(math.Pi/36*(float64(i)+0.5)) * math.Cos(math.Pi/72*float64(2*i+19)*float64(2*k+1)) / 3
		}
	}
	var cs, ca [8]float64
	for i, c := range []float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037} {
		cs[i] = 1 / math.Sqrt(1+c*c)
		ca[i] = c / math.Sqrt(1+c*c)
	}
	const size = 512 + 35*32
	return transform{"MP3", 576, size, 32, func() func([]float64, int, int, [][]float64) {
		var sub [32][]float64
		phase := -1
		return func(x []float64, offset, frames int, out [][]float64) {
			slots := 18*frames + 36
			for b := range sub {
				if len(sub[b]) < slots {
					sub[b] = make([]float64, slots)
				}
			}
			var folded [64]float64
			for s := 0; s < slots && phase != offset%32; s++ {
				if offset%32+32*s+512 > len(x) {
					for b := range sub {
						sub[b][s] = 0
					}
					continue
				}
				in := x[offset%32+32*s:][:512]
				// The cosine has a period of 128 and changes sign after 64.
				clear(folded[:])
				for i := range 512 {
					v := in[511-i] * h[i]
					if i/64%2 == 1 {
						v = -v
					}
					folded[i%64] += v
				}
				for b := range 32 {
					v := 0.0
					for i, f := range folded {
						v += f * matrix[b][i]
					}
					if s%2 == 1 && b%2 == 1 { // frequency inversion
						v = -v
					}
					sub[b][s] = v
				}
			}
			phase = offset % 32
			first := offset / 32
			for f := range frames {
				y := out[f]
				for b := range 32 {
					in := sub[b][first+18*f:][:36]
					// Frequency inversion depends on the slot within the frame.
					sign := 1.0
					if first%2 == 1 && b%2 == 1 {
						sign = -1
					}
					for k := range 18 {
						v := 0.0
						for i, c := range long[k] {
							v += c * in[i]
						}
						v *= sign
						y[18*b+k] = v
					}
				}
				for b := 1; b < 32; b++ {
					for i := range 8 {
						u, d := y[18*b-1-i], y[18*b+i]
						y[18*b-1-i] = u*cs[i] + d*ca[i]
						y[18*b+i] = d*cs[i] - u*ca[i]
					}
				}
			}
		}
	}}
}

var matrix = func() (m [32][64]float64) {
	for b := range m {
		for i := range m[b] {
			m[b][i] = math.Cos(float64(2*b+1) * float64(i-16) * math.Pi / 64)
		}
	}
	return
}()
