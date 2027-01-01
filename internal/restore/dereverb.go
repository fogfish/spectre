package restore

import (
	"fmt"
	"math"
	"math/cmplx"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/dsp"
)

// Parameters of the prediction: late reverberation starts 35 ms after the sound
// and is predicted from the 190 ms before that.
const (
	wpeDelay = 3
	wpeTaps  = 16
	wpeBlock = 15.0 // seconds with a constant room
	wpeFade  = 0.5
)

// dereverb subtracts late reverberation that is predictable from the past of
// each frequency (weighted prediction error, Nakatani and others, 2010), then
// suppresses the rest of the decay.
func dereverb(j *job) (string, error) {
	n := fftSize(j.in.Rate, 0.043)
	hop, ch, rate := n/4, j.in.Channels, float64(j.in.Rate)
	block, fade := int64(wpeBlock*rate), int64(wpeFade*rate)
	count := int((j.in.Frames + block - 1) / block)
	if count > 1 && j.in.Frames-int64(count-1)*block < block/2 {
		count-- // a short rest is added to the last block
	}
	rd := j.in.NewReader()
	tail := make([]float64, int(fade)*ch) // end of the previous block
	before, after := 0.0, 0.0
	var decays []float64
	for b := range count {
		from, to := int64(b)*block, int64(b+1)*block
		if b == count-1 {
			to = j.in.Frames
		}
		// Blocks overlap by the length of the fade.
		end := min(to+fade, j.in.Frames)
		raw := make([]float32, int(end-from)*ch)
		if err := rd.Interleaved(from, raw); err != nil {
			return "", err
		}
		wet := j.e.T1*rate > float64(from) && j.e.T0*rate < float64(end)
		y := make([]float64, len(raw))
		if wet {
			var err error
			var decay float64
			if y, decay, err = j.predict(raw, n, hop); err != nil {
				return "", err
			}
			if decay > 0 {
				decays = append(decays, decay)
			}
		} else {
			for i, v := range raw {
				y[i] = float64(v)
			}
		}
		for i := range y {
			s := from + int64(i/ch)
			if t := float64(s) / rate; t < j.e.T0 || t >= j.e.T1 {
				y[i] = float64(raw[i])
			}
		}
		next := make([]float64, len(tail))
		copy(next, y[int(to-from)*ch:])
		if b > 0 {
			for i := range tail {
				if i < len(y) {
					w := float64(i/ch) / float64(fade)
					y[i] = y[i]*w + tail[i]*(1-w)
				}
			}
		}
		tail = next
		out := make([]float32, int(to-from)*ch)
		for i := range out {
			before += float64(raw[i]) * float64(raw[i])
			after += y[i] * y[i]
			out[i] = float32(y[i])
		}
		if err := j.out.Write(out); err != nil {
			return "", err
		}
		j.progress(float64(b+1) / float64(count))
	}
	if before == 0 {
		return "the recording is silent", nil
	}
	if len(decays) == 0 {
		return "no free decay was found, only predictable reverberation is reduced", nil
	}
	slices.Sort(decays)
	change := db(after) - db(before)
	res := fmt.Sprintf("late reverberation reduced, decay after prediction about %.1f s, total level changed by %.1f dB", decays[len(decays)/2], change)
	if change < -4 {
		res += "; this is much, sustained notes or hum were probably reduced too"
	}
	return res, nil
}

// predict removes late reverberation from one block of interleaved samples. It
// also returns the decay time that was left by the prediction, 0 if unknown.
func (j *job) predict(raw []float32, n, hop int) ([]float64, float64, error) {
	ch, length := j.in.Channels, len(raw)/j.in.Channels
	frames := (length+n)/hop + 1
	bins := n/2 + 1
	win, fft := rootHann(n), dsp.NewFFT(n)
	start := func(f int) int { return (f+1)*hop - n }

	// x[bin][c*frames+f]; both channels travel in one complex transform.
	x := make([][]complex128, bins)
	for k := range x {
		x[k] = make([]complex128, ch*frames)
	}
	err := analysis.Parallel(j.ctx, frames, func() func(int) error {
		z := make([]complex128, n)
		return func(f int) error {
			for i, w := range win {
				z[i] = 0
				if s := start(f) + i; s >= 0 && s < length {
					if ch == 2 {
						z[i] = complex(w*float64(raw[2*s]), w*float64(raw[2*s+1]))
					} else {
						z[i] = complex(w*float64(raw[s]), 0)
					}
				}
			}
			fft.Forward(z)
			for k := range bins {
				a, b := z[k], cmplx.Conj(z[(n-k)%n])
				x[k][f] = (a + b) / 2
				if ch == 2 {
					x[k][frames+f] = (a - b) / 2 * complex(0, -1)
				}
			}
			return nil
		}
	})
	if err != nil {
		return nil, 0, err
	}
	strength := j.e.strength()
	err = analysis.Parallel(j.ctx, bins, func() func(int) error {
		return func(k int) error {
			wpe(x[k], ch, frames)
			return nil
		}
	})
	if err != nil {
		return nil, 0, err
	}
	step := float64(hop) / float64(j.in.Rate)
	decay := decayTime(x, ch, frames, step)
	if decay > 0 && strength > 0 {
		fall := math.Pow(10, -6*step*(wpeDelay+1)/decay)
		for k := range x {
			suppress(x[k], ch, frames, fall, strength)
		}
	}
	out := make([]float64, length*ch)
	z := make([]complex128, n)
	for f := range frames {
		for k := range bins {
			l, r := x[k][f], complex128(0)
			if ch == 2 {
				r = x[k][frames+f]
			}
			z[k] = l + r*complex(0, 1)
			if k > 0 && k < n/2 {
				z[n-k] = cmplx.Conj(l) + cmplx.Conj(r)*complex(0, 1)
			}
		}
		fft.Inverse(z)
		for i, w := range win {
			if s := start(f) + i; s >= 0 && s < length {
				out[s*ch] += real(z[i]) * w / 2
				if ch == 2 {
					out[s*ch+1] += imag(z[i]) * w / 2
				}
			}
		}
	}
	return out, decay, nil
}

// wpe processes one frequency in place. All channels predict each channel.
func wpe(x []complex128, ch, frames int) {
	size := ch * wpeTaps
	if frames < 4*size {
		return
	}
	y := append([]complex128(nil), x...)
	power := make([]float64, frames)
	past := make([]complex128, size)
	gather := func(f int) {
		for c := range ch {
			for t := range wpeTaps {
				past[c*wpeTaps+t] = 0
				if g := f - wpeDelay - t; g >= 0 {
					past[c*wpeTaps+t] = x[c*frames+g]
				}
			}
		}
	}
	for range 3 {
		mean := 0.0
		for f := range power {
			power[f] = 0
			for c := range ch {
				v := y[c*frames+f]
				power[f] += (real(v)*real(v) + imag(v)*imag(v)) / float64(ch)
			}
			mean += power[f] / float64(frames)
		}
		if mean < 1e-16 {
			return
		}
		r, q := make([]complex128, size*size), make([]complex128, size*ch)
		for f := range frames {
			gather(f)
			w := complex(1/(power[f]+1e-4*mean), 0)
			for a, u := range past {
				u *= w
				for b := 0; b <= a; b++ {
					r[a*size+b] += u * cmplx.Conj(past[b])
				}
				for c := range ch {
					q[a*ch+c] += u * cmplx.Conj(x[c*frames+f])
				}
			}
		}
		if !solve(r, q, size, ch) {
			return
		}
		for f := range frames {
			gather(f)
			for c := range ch {
				var s complex128
				for a, u := range past {
					s += cmplx.Conj(q[a*ch+c]) * u
				}
				y[c*frames+f] = x[c*frames+f] - s
			}
		}
	}
	copy(x, y)
}

// decayTime estimates the time in which the sound falls by 60 dB. Pauses after
// loud sound decay with the room, never faster; hence fast decays measure it.
func decayTime(x [][]complex128, ch, frames int, hop float64) float64 {
	lv := make([]float64, frames)
	for f := range lv {
		s := 0.0
		for _, v := range x[1:] {
			for c := range ch {
				u := v[c*frames+f]
				s += real(u)*real(u) + imag(u)*imag(u)
			}
		}
		lv[f] = db(s)
	}
	size := max(4, int(0.12/hop))
	var rates []float64
	for f := 0; f+size <= frames; f++ {
		if lv[f] < -60 || lv[f]-lv[f+size-1] < 4 {
			continue
		}
		var sx, sy, sxx, sxy, syy float64
		for i := range size {
			u, v := float64(i), lv[f+i]
			sx, sy, sxx, sxy, syy = sx+u, sy+v, sxx+u*u, sxy+u*v, syy+v*v
		}
		n := float64(size)
		cov, vx, vy := n*sxy-sx*sy, n*sxx-sx*sx, n*syy-sy*sy
		// Only straight lines in decibel are free decays.
		if cov < 0 && cov*cov > 0.95*vx*vy {
			rates = append(rates, -cov/vx/hop)
		}
	}
	if len(rates) < 5 {
		return 0
	}
	slices.Sort(rates)
	return min(3, 60/rates[len(rates)*8/10])
}

// suppress lowers what the decay of earlier sound explains (Lebart and others,
// 2001).
func suppress(x []complex128, ch, frames int, fall, strength float64) {
	least := math.Pow(10, -(6+24*strength)/20)
	smooth := make([]float64, frames)
	g, s := 1.0, 0.0
	for f := range frames {
		p := 1e-20
		for c := range ch {
			v := x[c*frames+f]
			p += real(v)*real(v) + imag(v)*imag(v)
		}
		s = 0.6*s + 0.4*p
		smooth[f] = s
		if f < wpeDelay+1 {
			continue
		}
		late := 2 * strength * fall * smooth[f-wpeDelay-1]
		want := max(least, math.Sqrt(max(0, 1-late/p)))
		// Gains open at once and close within a few frames.
		g = max(want, 0.5*g+0.5*want)
		for c := range ch {
			x[c*frames+f] *= complex(g, 0)
		}
	}
}

// solve finds the solution of r*g = q in q; r is Hermitian, its lower triangle
// is given and destroyed.
func solve(r, q []complex128, n, m int) bool {
	trace := 0.0
	for i := range n {
		trace += real(r[i*n+i]) / float64(n)
	}
	for i := range n {
		for k := 0; k <= i; k++ {
			s := r[i*n+k]
			if i == k {
				s += complex(1e-6*trace, 0)
			}
			for e := range k {
				s -= r[i*n+e] * cmplx.Conj(r[k*n+e])
			}
			if i > k {
				r[i*n+k] = s / r[k*n+k]
				continue
			}
			if d := real(s); d <= 0 || math.IsNaN(d) {
				return false
			}
			r[i*n+i] = complex(math.Sqrt(real(s)), 0)
		}
	}
	for c := range m {
		for i := range n {
			s := q[i*m+c]
			for k := range i {
				s -= r[i*n+k] * q[k*m+c]
			}
			q[i*m+c] = s / r[i*n+i]
		}
		for i := n - 1; i >= 0; i-- {
			s := q[i*m+c]
			for k := i + 1; k < n; k++ {
				s -= cmplx.Conj(r[k*n+i]) * q[k*m+c]
			}
			q[i*m+c] = s / r[i*n+i]
		}
	}
	return true
}
