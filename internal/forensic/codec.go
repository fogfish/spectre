package forensic

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/media"
)

// Codec describes traces of lossy coding. An encoder rounds weak coefficients
// of its transform to zero. They are zero again only if the same transform is
// applied at the same frame position.
type Codec struct {
	Name     string  `json:"name"`
	Gain     float64 `json:"gain"`     // additional share of vanishing coefficients
	Offset   int     `json:"offset"`   // position of the frame grid, samples
	Expected bool    `json:"expected"` // the imported file itself uses this codec
}

const vanish = 0.7 / 32768 // rounding to 16 bit leaves coefficients below it

func transforms() []transform {
	return []transform{windowed("AAC", sineWindow(2048)), windowed("AAC", kbdWindow(2048, 4)),
		windowed("Vorbis", vorbisWindow(2048)), mp3()}
}

// load reads mono samples of one signal; the range may exceed the recording.
func load(p *media.PCM, signal string, at int64, n int) ([]float64, error) {
	raw, mono := make([]float32, n*p.Channels), make([]float32, n)
	if err := p.NewReader().Interleaved(at, raw); err != nil {
		return nil, err
	}
	media.Mix(raw, p.Channels, signal, mono)
	x := make([]float64, n)
	for i, v := range mono {
		x[i] = float64(v)
	}
	return x, nil
}

func matrixOf(frames, n int) [][]float64 {
	m := make([][]float64, frames)
	for i := range m {
		m[i] = make([]float64, n)
	}
	return m
}

// useful selects coefficients that rarely vanish at arbitrary positions. Above
// the band limit everything vanishes, which proves nothing.
func useful(tr transform, x []float64, frames int) []int {
	const probes = 8
	run, out, count := tr.make(), matrixOf(frames, tr.hop), make([]int, tr.hop)
	for o := range probes {
		run(x, o*tr.hop/probes+o, frames, out)
		for _, y := range out {
			for k, v := range y {
				if math.Abs(v) < vanish {
					count[k]++
				}
			}
		}
	}
	var use []int
	for k := tr.hop / 40; k < tr.hop; k++ {
		if float64(count[k]) < 0.3*float64(probes*frames) {
			use = append(use, k)
		}
	}
	return use
}

func share(out [][]float64, use []int) float64 {
	n := 0
	for _, y := range out {
		for _, k := range use {
			if math.Abs(y[k]) < vanish {
				n++
			}
		}
	}
	return float64(n) / float64(len(out)*len(use))
}

// need is the number of samples that search reads.
func need(tr transform, frames int) int { return frames*tr.hop + tr.size }

// search tries every frame position. ok tells that one of them stands out.
func search(ctx context.Context, tr transform, x []float64, frames int) (offset int, gain float64, ok bool, err error) {
	use := useful(tr, x, frames)
	if len(use) < tr.hop/20 {
		return 0, 0, false, nil
	}
	p := make([]float64, tr.hop)
	// Work is divided into groups of offsets with a common phase.
	groups := max(tr.phase, 32)
	err = analysis.Parallel(ctx, groups, func() func(int) error {
		run, out := tr.make(), matrixOf(frames, tr.hop)
		return func(g int) error {
			for o := g; o < tr.hop; o += groups {
				run(x, o, frames, out)
				p[o] = share(out, use)
			}
			return nil
		}
	})
	if err != nil {
		return 0, 0, false, err
	}
	best := 0
	for o, v := range p {
		if v > p[best] {
			best = o
		}
	}
	rest := make([]float64, 0, len(p))
	for o, v := range p {
		if d := abs(o - best); min(d, tr.hop-d) > 2 {
			rest = append(rest, v)
		}
	}
	slices.Sort(rest)
	mid, high := rest[len(rest)/2], rest[len(rest)-1]
	gain = p[best] - mid
	return best, gain, gain > 0.005 && gain > 2.5*(high-mid), nil
}

func abs(x int) int { return max(x, -x) }

// levels is the RMS per half second.
func levels(ctx context.Context, p *media.PCM) ([]float64, error) {
	n := p.Rate / 2
	out := make([]float64, p.Frames/int64(n)+1)
	err := analysis.Parallel(ctx, len(out), func() func(int) error {
		rd, x := p.NewReader(), make([]float32, n*p.Channels)
		return func(i int) error {
			if err := rd.Interleaved(int64(i)*int64(n), x); err != nil {
				return err
			}
			for _, v := range x {
				out[i] += float64(v) * float64(v) / float64(len(x))
			}
			out[i] = math.Sqrt(out[i])
			return nil
		}
	})
	return out, err
}

// trace is a codec with the signal in which it was found.
type trace struct {
	tr     transform
	signal string
	gain   float64
	offset int
}

func mod(a int64, n int) int { return int((a%int64(n) + int64(n)) % int64(n)) }

// findCodec looks at the loudest places of up to 6 parts of the recording.
func findCodec(ctx context.Context, p *media.PCM, lv []float64) (*trace, error) {
	const frames = 32
	parts := min(6, max(1, len(lv)/4))
	signals := []string{"mix"}
	if p.Channels == 2 {
		signals = append(signals, "l")
	}
	all := transforms()
	hits := map[[2]int][]trace{}
	for part := range parts {
		a, b := part*len(lv)/parts, (part+1)*len(lv)/parts
		loud := a
		for i := a; i < b; i++ {
			if lv[i] > lv[loud] {
				loud = i
			}
		}
		if lv[loud] < 1e-3 {
			continue
		}
		for s, signal := range signals {
			for t, tr := range all {
				n := need(tr, frames)
				at := max(0, min(int64(loud)*int64(p.Rate/2), p.Frames-int64(n)))
				x, err := load(p, signal, at, n)
				if err != nil {
					return nil, err
				}
				o, gain, ok, err := search(ctx, tr, x, frames)
				if err != nil {
					return nil, err
				}
				if ok {
					k := [2]int{s, t}
					hits[k] = append(hits[k], trace{tr, signal, gain, mod(at+int64(o), tr.hop)})
				}
			}
		}
		// Two places that agree on the codec are enough.
		if part >= 1 {
			for _, h := range hits {
				if len(h) >= 2 {
					part = parts
				}
			}
		}
		if part == parts {
			break
		}
	}
	var best *trace
	score := 0.0
	for _, h := range hits {
		sum := 0.0
		for _, x := range h {
			sum += x.gain
		}
		// A single weak hit in a long recording may be chance.
		if len(h) == 1 && parts > 2 && sum < 0.02 {
			continue
		}
		if sum > score {
			score = sum
			top := slices.MaxFunc(h, func(a, b trace) int { return cmp.Compare(a.gain, b.gain) })
			best = &top
		}
	}
	return best, nil
}

// gridShifts follows the frame position of the codec through the recording. A
// cut moves it, unless the removed part is a multiple of the frame length.
func gridShifts(ctx context.Context, p *media.PCM, t *trace, lv []float64, progress func(float64)) ([]analysis.Finding, error) {
	tr, rate := t.tr, float64(p.Rate)
	frames := 2 * max(4, int(math.Round(0.2*rate/float64(tr.hop))))
	size := need(tr, frames)
	step := frames * tr.hop
	count := int(p.Frames / int64(step))
	known := []int{t.offset}
	label := make([]int, count) // index into known, or -1
	// evaluate returns the offsets that stand out in window w.
	evaluate := func(w int, offsets []int) (int, error) {
		at := int64(w) * int64(step)
		x, err := load(p, t.signal, at, size)
		if err != nil {
			return -1, err
		}
		use := useful(tr, x, frames)
		if len(use) < tr.hop/20 {
			return -1, nil
		}
		run, out := tr.make(), matrixOf(frames, tr.hop)
		at2 := func(o int) float64 {
			run(x, mod(int64(o)-at, tr.hop), frames, out)
			return share(out, use)
		}
		best, top := -1, 0.0
		for i, o := range offsets {
			ref, high := 0.0, 0.0
			for k := 1; k <= 4; k++ {
				v := at2(o + k*tr.hop/5 + k)
				ref += v / 4
				high = max(high, v)
			}
			if g := at2(o) - ref; g > max(0.005, 0.25*t.gain) && g > 2.5*(high-ref) && g > top {
				best, top = i, g
			}
		}
		return best, nil
	}
	pass := func(windows []int, offsets []int, first int) error {
		return analysis.Parallel(ctx, len(windows), func() func(int) error {
			return func(i int) error {
				k, err := evaluate(windows[i], offsets)
				if k >= 0 {
					label[windows[i]] = first + k
				}
				return err
			}
		})
	}
	todo := make([]int, count)
	for i := range todo {
		todo[i], label[i] = i, -1
	}
	if err := pass(todo, known, 0); err != nil {
		return nil, err
	}
	// Windows that do not fit are searched for another position.
	for tries := 0; tries < 60; tries++ {
		progress(float64(tries) / 60)
		at, run := -1, 0
		for i := range count {
			if label[i] != -1 || lv[min(len(lv)-1, int(float64(i*step)/rate*2))] < 1e-3 {
				run = 0
				continue
			}
			// Two windows in a row keep transients out.
			if run++; run == 2 {
				at = i - 1
				break
			}
		}
		if at < 0 {
			break
		}
		x, err := load(p, t.signal, int64(at)*int64(step), need(tr, 2*frames))
		if err != nil {
			return nil, err
		}
		o, _, ok, err := search(ctx, tr, x, 2*frames)
		if err != nil {
			return nil, err
		}
		if o = mod(int64(at)*int64(step)+int64(o), tr.hop); !ok || slices.Contains(known, o) {
			label[at], label[at+1] = -2, -2
			continue
		}
		known = append(known, o)
		open := []int{}
		for i, l := range label {
			if l < 0 {
				open = append(open, i)
			}
		}
		if err := pass(open, []int{o}, len(known)-1); err != nil {
			return nil, err
		}
		if label[at] < 0 {
			label[at], label[at+1] = -2, -2
		}
	}
	var out []analysis.Finding
	last := -1
	for i, l := range label {
		if l < 0 {
			continue
		}
		// A single window with another label is not reliable.
		if last >= 0 && label[last] != l && (i+1 == count || label[i+1] == l || label[i+1] < 0) {
			cut, err := refine(p, t, known[label[last]], known[l], int64(last)*int64(step), int64(i+1)*int64(step)+int64(tr.size))
			if err != nil {
				return nil, err
			}
			d := mod(int64(known[l]-known[label[last]]), tr.hop)
			tol := float64(tr.hop) / rate
			out = append(out, analysis.Finding{Kind: "splice", Title: "Frame grid shift",
				Detail:   fmt.Sprintf("The %s frames move by %d of %d samples: audio was cut, inserted or replaced here after coding", tr.name, d, tr.hop),
				Severity: 0.95, T0: max(0, cut-tol), T1: min(cut+tol, p.Duration()), F1: rate / 2})
		}
		last = i
	}
	return out, nil
}

// refine finds the moment between from and to where the grid a gives way to b.
func refine(p *media.PCM, t *trace, a, b int, from, to int64) (float64, error) {
	tr := t.tr
	frames := int((to - from) / int64(tr.hop))
	x, err := load(p, t.signal, from, need(tr, frames))
	if err != nil {
		return 0, err
	}
	use := useful(tr, x, frames)
	curve := func(o int) ([]float64, int) {
		run, out := tr.make(), matrixOf(frames, tr.hop)
		o = mod(int64(o)-from, tr.hop)
		run(x, o, frames, out)
		v := make([]float64, frames)
		for i := range out {
			v[i] = share(out[i:i+1], use)
		}
		return v, o
	}
	if len(use) == 0 {
		return float64(from+to) / 2 / float64(p.Rate), nil
	}
	va, oa := curve(a)
	vb, ob := curve(b)
	// Frames before the cut favour a, frames after it b.
	best, top, sum := 0, math.Inf(-1), 0.0
	for c := 0; c <= frames; c++ {
		if sum > top {
			best, top = c, sum
		}
		if c < frames {
			sum += va[c] - vb[c]
		}
	}
	// Frame best of grid a contains the cut, as frame best-1 of grid b does.
	at := float64(from) + float64(best*tr.hop) + float64(oa+ob)/2 + float64(tr.size-tr.hop)/2
	return at / float64(p.Rate), nil
}
