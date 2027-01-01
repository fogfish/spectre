package restore

import (
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

// fftSize is the power of two nearest to the duration.
func fftSize(rate int, seconds float64) int {
	return 1 << max(6, int(math.Round(math.Log2(float64(rate)*seconds))))
}

func rootHann(n int) []float64 {
	w := dsp.Window("hann", n)
	for i := range w {
		w[i] = math.Sqrt(w[i])
	}
	return w
}

// frames reads windowed complex frames: left is real, right is imaginary.
type frames struct {
	n   int
	rd  *media.Reader
	fft *dsp.FFT
	win []float64
	raw []float32
	z   []complex128
}

func newFrames(p *media.PCM, n int) *frames {
	return &frames{n, p.NewReader(), dsp.NewFFT(n), rootHann(n), make([]float32, n*p.Channels), make([]complex128, n)}
}

func (f *frames) read(start int64) error {
	if err := f.rd.Interleaved(start, f.raw); err != nil {
		return err
	}
	for i, w := range f.win {
		if f.rd.Channels == 2 {
			f.z[i] = complex(w*float64(f.raw[2*i]), w*float64(f.raw[2*i+1]))
		} else {
			f.z[i] = complex(w*float64(f.raw[i]), 0)
		}
	}
	return nil
}

// power per bin of the transformed frame, summed over channels.
func (f *frames) power(out []float64) {
	for k := range out {
		a, b := f.z[k], f.z[(f.n-k)%f.n]
		out[k] = (real(a)*real(a) + imag(a)*imag(a) + real(b)*real(b) + imag(b)*imag(b)) / 2
	}
}

// mask applies a real gain per bin by overlap-add. active selects frames by
// their centre in seconds; others are copied. f receives the power of the frame
// and fills gains, which are preset to 1.
func (j *job) mask(n int, active func(t float64) bool, f func(t float64, pow, gain []float64)) error {
	hop, ch := n/4, j.in.Channels
	fr := newFrames(j.in, n)
	pow, g := make([]float64, n/2+1), make([]float64, n/2+1)
	acc, out := make([]complex128, n), make([]float32, hop*ch)
	// The squared windows add up to 2 at 75 % overlap.
	for at := int64(hop - n); at < j.in.Frames; at += int64(hop) {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		if err := fr.read(at); err != nil {
			return err
		}
		if t := float64(at+int64(n/2)) / float64(j.in.Rate); active(t) {
			fr.fft.Forward(fr.z)
			fr.power(pow)
			for k := range g {
				g[k] = 1
			}
			f(t, pow, g)
			for k, v := range g {
				c := complex(v, 0)
				fr.z[k] *= c
				if k > 0 && k < n/2 {
					fr.z[n-k] *= c
				}
			}
			fr.fft.Inverse(fr.z)
		}
		for i, w := range fr.win {
			acc[i] += fr.z[i] * complex(w/2, 0)
		}
		if at >= 0 {
			for i := range hop {
				if ch == 2 {
					out[2*i], out[2*i+1] = float32(real(acc[i])), float32(imag(acc[i]))
				} else {
					out[i] = float32(real(acc[i]))
				}
			}
			if err := j.out.Write(out[:min(int64(hop), j.in.Frames-at)*int64(ch)]); err != nil {
				return err
			}
			j.progress(float64(at) / float64(j.in.Frames))
		}
		copy(acc, acc[hop:])
		clear(acc[n-hop:])
	}
	return nil
}

// binRange converts the frequency range of the edit to bins [a, b).
func (j *job) binRange(n int) (int, int) {
	hz := float64(j.in.Rate) / float64(n)
	a := int(math.Round(j.e.F0 / hz))
	return min(a, n/2), min(n/2+1, max(a+1, int(math.Round(j.e.F1/hz))+1))
}

func gain(j *job) (string, error) {
	n := fftSize(j.in.Rate, 0.085)
	// Short regions need time resolution more than frequency resolution.
	for n > 256 && float64(n)/float64(j.in.Rate) > j.e.T1-j.e.T0 {
		n /= 2
	}
	v := math.Pow(10, j.e.Gain/20)
	set := make([]bool, n/2+1)
	err := j.mask(n, func(t float64) bool { return j.e.Outside || (t >= j.e.T0 && t < j.e.T1) }, func(t float64, _, g []float64) {
		j.inside(n, t, set)
		for k, in := range set {
			if in != j.e.Outside {
				g[k] = v
			}
		}
	})
	where := "inside"
	if j.e.Outside {
		where = "outside"
	}
	return fmt.Sprintf("%+.1f dB %s of the region", j.e.Gain, where), err
}

// meanPower averages the spectrum over frames that lie in [t0, t1].
func (j *job) meanPower(n int, t0, t1 float64) ([]float64, int, error) {
	fr, pow, sum := newFrames(j.in, n), make([]float64, n/2+1), make([]float64, n/2+1)
	count := 0
	rate := float64(j.in.Rate)
	for at := int64(math.Ceil(max(0, t0) * rate)); at+int64(n) <= min(int64(t1*rate), j.in.Frames); at += int64(n / 4) {
		if err := j.ctx.Err(); err != nil {
			return nil, 0, err
		}
		if err := fr.read(at); err != nil {
			return nil, 0, err
		}
		fr.fft.Forward(fr.z)
		fr.power(pow)
		for k, v := range pow {
			sum[k] += v
		}
		count++
	}
	for k := range sum {
		sum[k] /= float64(max(count, 1))
	}
	return sum, count, nil
}

// heal lowers the region to the level of its surroundings in time.
func heal(j *job) (string, error) {
	n := fftSize(j.in.Rate, 0.043)
	rate := float64(j.in.Rate)
	e, frame := j.e, float64(n)/rate
	d := max(2*frame, min(0.5, e.T1-e.T0))
	before, nb, err := j.meanPower(n, e.T0-d, e.T0)
	if err != nil {
		return "", err
	}
	after, na, err := j.meanPower(n, e.T1, e.T1+d)
	if err != nil {
		return "", err
	}
	switch {
	case nb+na == 0:
		return "", fmt.Errorf("heal: no sound next to the region")
	case nb == 0:
		before = after
	case na == 0:
		after = before
	}
	set := make([]bool, n/2+1)
	lost, total := 0.0, 0.0
	err = j.mask(n, func(t float64) bool { return t > e.T0-frame/2 && t < e.T1+frame/2 }, func(t float64, pow, g []float64) {
		x := max(0, min(1, (t-e.T0)/(e.T1-e.T0)))
		// Frames that only touch the region at its ends use its nearest shape.
		j.inside(n, max(e.T0, min(t, e.T1-1e-9)), set)
		for k, in := range set {
			if !in {
				continue
			}
			// Interpolation in decibel; noise fluctuates, so 3 dB are allowed.
			target := math.Pow(max(before[k], 1e-20), 1-x) * math.Pow(max(after[k], 1e-20), x)
			if pow[k] > 2*target {
				g[k] = math.Sqrt(target / pow[k])
			}
			total += pow[k]
			lost += pow[k] * (1 - g[k]*g[k])
		}
	})
	if total == 0 {
		return "the region is silent", err
	}
	return fmt.Sprintf("the region is %.1f dB quieter", -db(1-min(lost/total, 1-1e-12))), err
}

// noiseTrack estimates the noise power per bin in blocks of 5 seconds.
func (j *job) noiseTrack(n int) ([][]float64, float64, error) {
	block := min(5, j.in.Duration())
	hop := max(1, int64(block*float64(j.in.Rate)))
	count := int((j.in.Frames + hop - 1) / hop)
	out := make([][]float64, 0, count)
	fr := newFrames(j.in, n)
	for i := range count {
		if err := j.ctx.Err(); err != nil {
			return nil, 0, err
		}
		j.progress(0.5 * float64(i) / float64(count))
		// The last block is moved back to have the full length.
		start := max(0, min(int64(i)*hop, j.in.Frames-hop))
		var rows [][]float64
		for at := start; at+int64(n) <= start+hop; at += int64(n / 2) {
			if err := fr.read(at); err != nil {
				return nil, 0, err
			}
			fr.fft.Forward(fr.z)
			p := make([]float64, n/2+1)
			fr.power(p)
			total := 0.0
			for _, v := range p {
				total += v
			}
			if total > 1e-9 { // digital silence is not the noise of interest
				rows = append(rows, p)
			}
		}
		noise, col := make([]float64, n/2+1), make([]float64, len(rows))
		for k := range noise {
			if len(rows) == 0 {
				break
			}
			for r := range rows {
				col[r] = rows[r][k]
			}
			slices.Sort(col)
			// The power of Gaussian noise is exponentially distributed.
			noise[k] = col[len(col)/5] / -math.Log(0.8)
		}
		out = append(out, noise)
	}
	return out, block, nil
}

// denoise is the log-spectral amplitude estimator with decision directed
// signal to noise ratio (Ephraim and Malah, 1985).
func denoise(j *job) (string, error) {
	n := fftSize(j.in.Rate, 0.043)
	var (
		track [][]float64
		block = 1.0
		err   error
		how   = "tracked"
	)
	if len(j.e.Noise) == 2 {
		how = "learned"
		p, count, e := j.meanPower(n, j.e.Noise[0], j.e.Noise[1])
		if err = e; err == nil && count == 0 {
			err = fmt.Errorf("denoise: the noise sample is too short")
		}
		track = [][]float64{p}
	} else {
		track, block, err = j.noiseTrack(n)
	}
	if err != nil {
		return "", err
	}
	over := math.Pow(10, (j.e.strength()-0.5)*1.2) // -6 to +6 dB
	least := math.Pow(10, -j.e.Reduction/20)
	a, b := j.binRange(n)
	prior := make([]float64, n/2+1) // clean power over noise of the last frame
	var in, out float64
	lsa := lsaTable()
	err = j.mask(n, func(t float64) bool { return t >= j.e.T0-0.3 && t <= j.e.T1 }, func(t float64, pow, g []float64) {
		pos := max(0, min(float64(len(track)-1), t/block-0.5))
		i := int(pos)
		lo, hi, x := track[i], track[min(i+1, len(track)-1)], pos-float64(i)
		for k := a; k < b; k++ {
			noise := over * (lo[k]*(1-x) + hi[k]*x)
			if noise < 1e-18 {
				continue
			}
			post := min(pow[k]/noise, 1e6)
			xi := max(0.98*prior[k]+0.02*max(post-1, 0), 0.003)
			wiener := xi / (1 + xi)
			v := wiener * lsa(wiener*post)
			prior[k] = v * v * post
			if t >= j.e.T0 { // earlier frames only warm up the estimator
				g[k] = max(least, min(1, v))
				in += pow[k]
				out += pow[k] * g[k] * g[k]
			}
		}
	})
	return fmt.Sprintf("noise %s, total level in the region changed by %.1f dB", how, db(out)-db(in)), err
}

// lsaTable tabulates exp(E1(v)/2) on a logarithmic axis.
func lsaTable() func(float64) float64 {
	const lo, step, size = -6.0, 0.01, 800
	var t [size]float64
	for i := range t {
		t[i] = math.Exp(dsp.ExpInt(math.Pow(10, lo+step*float64(i))) / 2)
	}
	return func(v float64) float64 {
		i := int((math.Log10(max(v, 1e-6)) - lo) / step)
		if i >= size {
			return 1
		}
		return t[max(i, 0)]
	}
}

// rotor is a complex oscillator without accumulating trigonometric calls.
func rotor(f float64, rate int) complex128 { return cmplx.Rect(1, 2*math.Pi*f/float64(rate)) }
