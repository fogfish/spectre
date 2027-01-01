package restore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/media"
)

const maxLasso = 2000

// bounds sets the region to the rectangle around the lasso.
func (e *Edit) bounds(dur, nyq float64) error {
	if len(e.Lasso) < 3 || len(e.Lasso) > maxLasso {
		return fmt.Errorf("%s: a lasso has 3 to %d points", e.Op, maxLasso)
	}
	if e.Op != "gain" && e.Op != "heal" {
		return fmt.Errorf("%s does not accept a lasso", e.Op)
	}
	e.T0, e.T1, e.F0, e.F1 = math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	points := make([][2]float64, len(e.Lasso))
	for i, p := range e.Lasso {
		if math.IsNaN(p[0]+p[1]) || math.IsInf(p[0]+p[1], 0) {
			return fmt.Errorf("%s: parameters must be finite", e.Op)
		}
		p[0], p[1] = max(0, min(dur, p[0])), max(0, min(nyq, p[1]))
		points[i] = p
		e.T0, e.T1, e.F0, e.F1 = min(e.T0, p[0]), max(e.T1, p[0]), min(e.F0, p[1]), max(e.F1, p[1])
	}
	e.Lasso = points
	return nil
}

// spans lists frequency intervals of the region at time t. A lasso is closed
// and follows the even-odd rule. web/static/lasso.js mirrors it.
func (e Edit) spans(t float64) [][2]float64 {
	if len(e.Lasso) == 0 {
		if t < e.T0 || t >= e.T1 {
			return nil
		}
		return [][2]float64{{e.F0, e.F1}}
	}
	var cut []float64
	for i, a := range e.Lasso {
		b := e.Lasso[(i+1)%len(e.Lasso)]
		if (a[0] <= t) != (b[0] <= t) {
			cut = append(cut, a[1]+(b[1]-a[1])*(t-a[0])/(b[0]-a[0]))
		}
	}
	slices.Sort(cut)
	var out [][2]float64
	for i := 0; i+1 < len(cut); i += 2 {
		out = append(out, [2]float64{cut[i], cut[i+1]})
	}
	return out
}

// inside marks the bins of the region at time t. An interval has at least one
// bin.
func (j *job) inside(n int, t float64, set []bool) {
	clear(set)
	hz := float64(j.in.Rate) / float64(n)
	for _, s := range j.e.spans(t) {
		a := min(n/2, int(math.Round(s[0]/hz)))
		for k := a; k <= min(n/2, max(a, int(math.Round(s[1]/hz)))); k++ {
			set[k] = true
		}
	}
}

// memory collects samples.
type memory struct{ x []float32 }

func (m *memory) Write(x []float32) error {
	m.x = append(m.x, x...)
	return nil
}

// MaxListen limits the length of an extract, seconds.
const MaxListen = 600

// Extract returns only the sound inside of a region, for the time of the
// region, as interleaved samples.
func Extract(ctx context.Context, in *media.PCM, region Edit) ([]float32, error) {
	region.Op, region.Gain, region.Outside = "gain", -120, true
	e, err := region.Normalise(in.Format)
	if err != nil {
		return nil, err
	}
	if e.T1-e.T0 > MaxListen {
		return nil, fmt.Errorf("the selection is longer than %d minutes, solo the band instead", MaxListen/60)
	}
	rate := float64(in.Rate)
	a, b := int64(math.Round(e.T0*rate)), int64(math.Round(e.T1*rate))
	if b <= a {
		return nil, errors.New("the selection is empty")
	}
	// The transform needs the sound around the region.
	pad := int64(in.Rate / 4)
	part := in.Slice(a-pad, b+pad)
	shift := float64(a-pad) / rate
	e.T0, e.T1 = e.T0-shift, e.T1-shift
	moved := make([][2]float64, len(e.Lasso))
	for i, p := range e.Lasso {
		moved[i] = [2]float64{p[0] - shift, p[1]}
	}
	e.Lasso = moved
	m := &memory{}
	if _, err := gain(&job{ctx, part, m, e, func(float64) {}}); err != nil {
		return nil, err
	}
	return m.x[pad*int64(in.Channels) : (pad+b-a)*int64(in.Channels)], nil
}
