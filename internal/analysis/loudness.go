package analysis

import (
	"context"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/media"
)

// biquad is a second order filter, direct form 2 transposed.
type biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func (q *biquad) next(x float64) float64 {
	y := q.b0*x + q.z1
	q.z1 = q.b1*x - q.a1*y + q.z2
	q.z2 = q.b2*x - q.a2*y
	return y
}

// kWeighting returns both stages of ITU-R BS.1770 for any sample rate.
func kWeighting(rate float64) [2]biquad {
	k := math.Tan(math.Pi * 1681.974450955533 / rate)
	const q1 = 0.7071752369554196
	vh := math.Pow(10, 3.999843853973347/20)
	vb := math.Pow(vh, 0.4996667741545416)
	a0 := 1 + k/q1 + k*k
	shelf := biquad{b0: (vh + vb*k/q1 + k*k) / a0, b1: 2 * (k*k - vh) / a0, b2: (vh - vb*k/q1 + k*k) / a0,
		a1: 2 * (k*k - 1) / a0, a2: (1 - k/q1 + k*k) / a0}
	k = math.Tan(math.Pi * 38.13547087602444 / rate)
	const q2 = 0.5003270373238773
	a0 = 1 + k/q2 + k*k
	return [2]biquad{shelf, {b0: 1, b1: -2, b2: 1, a1: 2 * (k*k - 1) / a0, a2: (1 - k/q2 + k*k) / a0}}
}

// LoudnessCurve is the K-weighted power of a time range in steps of 0.1 s.
type LoudnessCurve struct {
	t0    float64
	tenth []float64
}

// NewLoudnessCurve measures a time range.
func NewLoudnessCurve(ctx context.Context, p *media.PCM, t0, t1 float64) (*LoudnessCurve, error) {
	step := p.Rate / 10
	from, to := int64(t0*float64(p.Rate)), min(int64(t1*float64(p.Rate)), p.Frames)
	filters := make([][2]biquad, p.Channels)
	for c := range filters {
		filters[c] = kWeighting(float64(p.Rate))
	}
	rd, x := p.NewReader(), make([]float32, step*p.Channels)
	l := &LoudnessCurve{t0: t0}
	for at := from; at+int64(step) <= to; at += int64(step) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := rd.Interleaved(at, x); err != nil {
			return nil, err
		}
		sum := 0.0
		for i, v := range x {
			f := &filters[i%p.Channels]
			y := f[1].next(f[0].next(float64(v)))
			sum += y * y
		}
		l.tenth = append(l.tenth, sum/float64(step))
	}
	return l, nil
}

func lufs(power float64) float64 { return -0.691 + 10*math.Log10(max(power, 1e-20)) }
func power(lufs float64) float64 { return math.Pow(10, (lufs+0.691)/10) }

// blocks are means over n steps, every hop steps, louder than -70 LUFS.
func blocks(x []float64, n, hop int) (out []float64) {
	for i := 0; i+n <= len(x); i += hop {
		z := 0.0
		for _, v := range x[i : i+n] {
			z += v / float64(n)
		}
		if z > power(-70) {
			out = append(out, z)
		}
	}
	return out
}

// gate removes blocks quieter than the mean by more than the given dB.
func gate(z []float64, below float64) []float64 {
	limit := mean(z) * math.Pow(10, -below/10)
	return slices.DeleteFunc(slices.Clone(z), func(v float64) bool { return v <= limit })
}

func mean(z []float64) float64 {
	s := 0.0
	for _, v := range z {
		s += v
	}
	return s / float64(max(len(z), 1))
}

// Integrated loudness of a part of the curve in LUFS, ITU-R BS.1770. It is -70
// for silence and ranges shorter than 0.4 s.
func (l *LoudnessCurve) Integrated(t0, t1 float64) float64 {
	a := max(0, min(len(l.tenth), int(math.Round((t0-l.t0)*10))))
	b := max(a, min(len(l.tenth), int(math.Round((t1-l.t0)*10))))
	return max(-70, lufs(mean(gate(blocks(l.tenth[a:b], 4, 1), 10))))
}

// Range is the loudness range in LU, EBU Tech 3342. It is 0 for less than 3 s.
func (l *LoudnessCurve) Range() float64 {
	z := gate(blocks(l.tenth, 30, 1), 20)
	if len(z) == 0 {
		return 0
	}
	slices.Sort(z)
	at := func(q float64) float64 { return lufs(z[int(math.Round(q*float64(len(z)-1)))]) }
	return at(0.95) - at(0.10)
}

// Loudness is the integrated loudness of a time range in LUFS.
func Loudness(ctx context.Context, p *media.PCM, t0, t1 float64) (float64, error) {
	l, err := NewLoudnessCurve(ctx, p, t0, t1)
	if err != nil {
		return 0, err
	}
	return l.Integrated(t0, t1), nil
}
