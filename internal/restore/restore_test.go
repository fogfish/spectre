package restore

import (
	"bytes"
	"context"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fogfish/spectre/internal/media"
)

const rate = 48000

func pcm(t testing.TB, ch int, x []float64) *media.PCM {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.f32")
	w, err := media.CreatePCM(path)
	if err != nil {
		t.Fatal(err)
	}
	f := make([]float32, len(x))
	for i, v := range x {
		f[i] = float32(v)
	}
	if err := w.Write(f); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := media.OpenPCM(path, rate, ch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func apply(t testing.TB, ch int, x []float64, edits ...Edit) ([]float64, []Step) {
	t.Helper()
	p := pcm(t, ch, x)
	out := filepath.Join(t.TempDir(), "y.f32")
	steps, err := Apply(context.Background(), p, out, edits, func(float64) {})
	if err != nil {
		t.Fatal(err)
	}
	q, err := media.OpenPCM(out, rate, ch)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	y := make([]float32, len(x))
	if err := q.NewReader().Interleaved(0, y); err != nil {
		t.Fatal(err)
	}
	r := make([]float64, len(y))
	for i, v := range y {
		r[i] = float64(v)
	}
	return r, steps
}

// errDB is the level of a-b relative to b, over samples [from, to).
func errDB(a, b []float64, from, to int) float64 {
	d, s := 0.0, 0.0
	for i := from; i < to; i++ {
		d += (a[i] - b[i]) * (a[i] - b[i])
		s += b[i] * b[i]
	}
	return db(d / s)
}

func rms(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return db(s / float64(len(x)))
}

func white(n int, a float64) []float64 {
	r, x := rand.New(rand.NewSource(7)), make([]float64, n)
	for i := range x {
		x[i] = a * r.NormFloat64()
	}
	return x
}

// music is a sum of decaying notes, three per second.
func music(seconds int) []float64 {
	x := make([]float64, seconds*rate)
	for i := range x {
		s := float64(i) / rate
		n := int(s * 3)
		t := s - float64(n)/3
		f := 220 * math.Pow(2, float64((n*7)%12)/12)
		env := min(1, t/0.005) * math.Exp(-5*t)
		for h := 1.0; h < 5; h++ {
			x[i] += 0.15 / h * env * math.Sin(2*math.Pi*f*h*t)
		}
	}
	return x
}

func add(x, y []float64) []float64 {
	z := make([]float64, len(x))
	for i := range x {
		z[i] = x[i] + y[i]
	}
	return z
}

func TestGainRegion(t *testing.T) {
	t.Parallel()
	n := 4 * rate
	x := make([]float64, 2*n) // stereo: 1 kHz left, 5 kHz right
	for i := range n {
		s := 2 * math.Pi * float64(i) / rate
		x[2*i], x[2*i+1] = 0.1*math.Sin(1000*s), 0.1*math.Sin(5000*s)
	}
	y, _ := apply(t, 2, x, Edit{Op: "gain", T0: 1, T1: 2, F0: 800, F1: 1200, Gain: 12})
	want := make([]float64, len(x))
	copy(want, x)
	for i := int(1.1 * rate); i < int(1.9*rate); i++ {
		want[2*i] *= math.Pow(10, 12.0/20)
	}
	if e := errDB(y, want, int(2.2*rate), int(3.8*rate)); e > -60 {
		t.Errorf("region gain error %.1f dB", e)
	}
	// Away from the region the signal is reproduced.
	if e := errDB(y, x, 0, int(1.8*rate)); e > -120 {
		t.Errorf("error outside %.1f dB", e)
	}
	y, _ = apply(t, 2, x, Edit{Op: "gain", F0: 800, F1: 1200, Gain: -80, Outside: true})
	l, r := 0.0, 0.0
	for i := rate; i < 3*rate; i++ {
		l += y[2*i] * y[2*i]
		r += y[2*i+1] * y[2*i+1]
	}
	if d := db(l) - db(r); d < 75 {
		t.Errorf("isolation %.1f dB", d)
	}
}

func TestDenoise(t *testing.T) {
	t.Parallel()
	clean := music(12)
	clear(clean[:rate])
	noisy := add(clean, white(len(clean), 0.01))
	before := errDB(noisy, clean, rate, len(clean))
	for name, e := range map[string]Edit{
		"learned": {Op: "denoise", Noise: []float64{0, 0.9}},
		"tracked": {Op: "denoise"},
	} {
		y, steps := apply(t, 1, noisy, e)
		after := errDB(y, clean, rate, len(clean))
		quiet := rms(y[rate/5:rate*4/5]) - rms(noisy[rate/5:rate*4/5])
		t.Logf("%s: error %.1f -> %.1f dB, pause %.1f dB, %s", name, before, after, quiet, steps[0].Result)
		if before-after < 6 || quiet > -14 {
			t.Errorf("%s: error %.1f -> %.1f dB, pause %.1f dB", name, before, after, quiet)
		}
	}
}

func TestDehum(t *testing.T) {
	t.Parallel()
	clean := add(music(20), white(20*rate, 0.001))
	hum := make([]float64, len(clean))
	phase := 0.0
	for i := range hum { // mains drifts slowly
		phase += 2 * math.Pi * (50 + 0.1*math.Sin(2*math.Pi*float64(i)/rate/15)) / rate
		hum[i] = 0.05*math.Sin(phase) + 0.03*math.Sin(3*phase+1) + 0.01*math.Sin(5*phase)
	}
	x := add(clean, hum)
	y, steps := apply(t, 1, x, Edit{Op: "dehum"})
	rest := make([]float64, len(y))
	for i := range y {
		rest[i] = y[i] - clean[i]
	}
	d := rms(hum[rate:19*rate]) - rms(rest[rate:19*rate])
	t.Logf("hum reduced by %.1f dB, %s", d, steps[0].Result)
	if d < 15 || !strings.HasPrefix(steps[0].Result, "3 lines") {
		t.Errorf("hum reduced by %.1f dB, %s", d, steps[0].Result)
	}
	// The borders are as clean as the rest.
	for _, r := range [][]float64{rest[:rate/4], rest[len(rest)-rate/4:]} {
		if e := rms(r) - rms(hum); e > -12 {
			t.Errorf("hum at a border is reduced by %.1f dB only", -e)
		}
	}
	if y, _ = apply(t, 1, clean, Edit{Op: "dehum"}); errDB(y, clean, 0, len(y)) > -60 {
		t.Error("a clean recording was changed")
	}
}

func TestDeclick(t *testing.T) {
	t.Parallel()
	clean := add(music(10), white(10*rate, 0.0005))
	x := append([]float64(nil), clean...)
	at := []int{2*rate + 9000, 5*rate + 3000, 8*rate + 7777}
	for k, i := range at {
		for s := range 3 + 10*k {
			x[i+s] += 0.5 * math.Cos(float64(2*s))
		}
	}
	y, steps := apply(t, 1, x, Edit{Op: "declick"})
	t.Log(steps[0].Result)
	for _, i := range at {
		a, b := errDB(x, clean, i-100, i+100), errDB(y, clean, i-100, i+100)
		if a-b < 20 {
			t.Errorf("click at %d: error %.1f -> %.1f dB", i, a, b)
		}
	}
	for i := range x {
		if x[i] == clean[i] && y[i] != float64(float32(x[i])) && !near(i, at, 200) {
			t.Fatalf("sample %d changed away from clicks", i)
		}
	}
}

func near(i int, at []int, d int) bool {
	for _, a := range at {
		if i > a-d && i < a+d {
			return true
		}
	}
	return false
}

func TestDeclip(t *testing.T) {
	t.Parallel()
	clean := music(5)
	x := make([]float64, len(clean))
	for i, v := range clean {
		clean[i] = 3 * v
		x[i] = max(-0.5, min(0.5, 3*v))
	}
	y, steps := apply(t, 1, x, Edit{Op: "declip"})
	a, b := errDB(x, clean, 0, len(x)), errDB(y, clean, 0, len(x))
	t.Logf("error %.1f -> %.1f dB, %s", a, b, steps[0].Result)
	if a-b < 10 {
		t.Errorf("error %.1f -> %.1f dB", a, b)
	}
}

func TestFill(t *testing.T) {
	t.Parallel()
	clean := add(music(6), white(6*rate, 0.0005))
	x := append([]float64(nil), clean...)
	a := 3*rate + 4000
	clear(x[a : a+480]) // 10 ms
	y, steps := apply(t, 1, x, Edit{Op: "fill"})
	if e := errDB(y, clean, a, a+480); e > -12 {
		t.Errorf("gap error %.1f dB, %s", e, steps[0].Result)
	}
}

func TestHeal(t *testing.T) {
	t.Parallel()
	clean := white(6*rate, 0.01)
	x := append([]float64(nil), clean...)
	for i := 3 * rate; i < 3*rate+rate/2; i++ {
		x[i] += 0.3 * math.Sin(2*math.Pi*3000*float64(i)/rate)
	}
	y, _ := apply(t, 1, x, Edit{Op: "heal", T0: 2.98, T1: 3.52, F0: 2500, F1: 3500})
	if d := rms(y[3*rate:3*rate+rate/2]) - rms(clean[3*rate:3*rate+rate/2]); math.Abs(d) > 1.5 {
		t.Errorf("healed region differs by %.1f dB", d)
	}
}

func TestLevel(t *testing.T) {
	t.Parallel()
	x := white(20*rate, 0.1)
	for i := 10 * rate; i < 18*rate; i++ {
		x[i] *= 0.02
	}
	for i := 18 * rate; i < len(x); i++ {
		x[i] *= 0.001
	}
	y, steps := apply(t, 1, x, Edit{Op: "level"})
	loud, faint := rms(y[2*rate:8*rate]), rms(y[12*rate:16*rate])
	if math.Abs(loud+20) > 1.5 || math.Abs(faint+20) > 1.5 {
		t.Errorf("levels %.1f %.1f, %s", loud, faint, steps[0].Result)
	}
	for _, v := range y {
		if math.Abs(v) > 0.9 {
			t.Fatal("limiter failed")
		}
	}
}

func TestRecipeIsReproducibleAndValidated(t *testing.T) {
	t.Parallel()
	p := pcm(t, 1, add(music(4), white(4*rate, 0.01)))
	edits := []Edit{{Op: "denoise"}, {Op: "gain", Gain: 6, T0: 1, T1: 2}}
	var got [2][]byte
	for i := range got {
		out := filepath.Join(t.TempDir(), "y.f32")
		if _, err := Apply(context.Background(), p, out, edits, func(float64) {}); err != nil {
			t.Fatal(err)
		}
		got[i], _ = os.ReadFile(out)
	}
	if !bytes.Equal(got[0], got[1]) {
		t.Error("results differ")
	}
	for _, e := range []Edit{{Op: "x"}, {Op: "gain"}, {Op: "gain", Gain: 6, T0: 3, T1: 2}, {Op: "gain", Gain: math.NaN()},
		{Op: "heal"}, {Op: "denoise", Noise: []float64{1}}, {Op: "dehum", Hz: 400}} {
		if _, err := e.Normalise(p.Format); err == nil {
			t.Errorf("%+v is accepted", e)
		}
	}
	// Very short recordings must not fail badly.
	for _, op := range []string{"denoise", "declick", "declip", "fill", "level"} {
		for _, n := range []int{1, 100, 5000} {
			apply(t, 1, white(n, 0.1), Edit{Op: op})
		}
	}
}

func TestDereverb(t *testing.T) {
	t.Parallel()
	// Syllables: modulated harmonics and noise with pauses.
	n := 20 * rate
	dry, r := make([]float64, n), rand.New(rand.NewSource(3))
	phase, c := 0.0, 0.0
	for i := range dry {
		s := float64(i) / rate
		if i%(rate/20) == 0 {
			c = r.Float64()
		}
		on := math.Pow(max(0, math.Sin(2*math.Pi*1.3*s)), 0.5) * (0.5 + 0.5*c)
		phase += 2 * math.Pi * (130 + 25*math.Sin(2.1*s) + 10*math.Sin(7*s)) / rate
		for h := 1.0; h < 25; h++ {
			dry[i] += 0.1 * on * math.Sin(h*phase) / h
		}
		dry[i] += 0.02 * on * r.NormFloat64()
	}
	if testing.Short() { // enough to find data races
		apply(t, 1, dry, Edit{Op: "dereverb"})
		return
	}
	// A room with a decay of 0.6 s. What arrives within 35 ms is wanted.
	room := make([]float64, rate*6/10)
	room[0] = 1
	for i := 1; i < len(room); i++ {
		if r.Intn(8) == 0 {
			room[i] = 0.08 * r.NormFloat64() * math.Exp(-6.9*float64(i)/rate/0.6)
		}
	}
	conv := func(h []float64) []float64 {
		y := make([]float64, n)
		for k, v := range h {
			if v == 0 {
				continue
			}
			for i := k; i < n; i++ {
				y[i] += v * dry[i-k]
			}
		}
		return y
	}
	wet, early := conv(room), conv(room[:rate*35/1000])
	pause := func(x []float64) float64 {
		s, m := 0.0, 0
		for i := range x {
			// from 60 ms after each syllable until the next
			if p := math.Mod(float64(i)/rate*1.3, 1); p > 0.58 && p < 0.98 {
				s += x[i] * x[i]
				m++
			}
		}
		return db(s / float64(m))
	}
	zero, one := 0.0, 1.0
	for _, s := range []*float64{&zero, nil, &one} {
		y, steps := apply(t, 1, wet, Edit{Op: "dereverb", Strength: s})
		a, b := errDB(wet, early, rate, n), errDB(y, early, rate, n)
		q := pause(wet) - pause(y)
		t.Logf("error %.1f -> %.1f dB, pauses %.1f dB quieter, %s", a, b, q, steps[0].Result)
		if s == nil && (a-b < 2 || q < 6) {
			t.Error("too weak")
		}
	}
	// A dry recording stays mostly as it is.
	y, _ := apply(t, 1, dry, Edit{Op: "dereverb"})
	t.Logf("dry changed by %.1f dB", errDB(y, dry, rate, n))
	if e := errDB(y, dry, rate, n); e > -12 {
		t.Errorf("a dry recording changes by %.1f dB", e)
	}
}

func TestLasso(t *testing.T) {
	t.Parallel()
	n := 4 * rate
	x := make([]float64, n)
	for i := range x {
		s := 2 * math.Pi * float64(i) / rate
		x[i] = 0.1*math.Sin(1000*s) + 0.1*math.Sin(3000*s)
	}
	level := func(y []float64, f, t0, t1 float64) float64 {
		re, im := 0.0, 0.0
		a, b := int(t0*rate), int(t1*rate)
		for i := a; i < b; i++ {
			w := 1 - math.Cos(2*math.Pi*float64(i-a)/float64(b-a))
			re += w * y[i] * math.Cos(2*math.Pi*f*float64(i)/rate)
			im += w * y[i] * math.Sin(2*math.Pi*f*float64(i)/rate)
		}
		return 20 * math.Log10(20*math.Hypot(re, im)/float64(b-a)+1e-9)
	}
	// An L: 500..1500 Hz during 1..3 s, and up to 3500 Hz during 2..3 s.
	lasso := [][2]float64{{1, 500}, {3, 500}, {3, 3500}, {2, 3500}, {2, 1500}, {1, 1500}}
	y, _ := apply(t, 1, x, Edit{Op: "gain", Gain: -60, Lasso: lasso})
	for _, c := range []struct{ f, t0, t1, want float64 }{
		{1000, 0.1, 0.9, 0}, {1000, 1.1, 1.9, -60}, {1000, 2.1, 2.9, -60}, {1000, 3.1, 3.9, 0},
		{3000, 1.1, 1.9, 0}, {3000, 2.1, 2.9, -60},
	} {
		if l := level(y, c.f, c.t0, c.t1); math.Abs(l-c.want) > 2 {
			t.Errorf("%g Hz at %g s: %.1f dB, expected %g", c.f, c.t0, l, c.want)
		}
	}
	// Listening yields the complement, only for the time of the region.
	out, err := Extract(context.Background(), pcm(t, 1, x), Edit{Lasso: lasso})
	if err != nil || len(out) != 2*rate {
		t.Fatalf("%d %v", len(out), err)
	}
	z := make([]float64, n)
	for i, v := range out {
		z[rate+i] = float64(v)
	}
	if a, b, c := level(z, 1000, 1.1, 1.9), level(z, 3000, 1.1, 1.9), level(z, 3000, 2.1, 2.9); math.Abs(a) > 0.1 || b > -80 || math.Abs(c) > 0.1 {
		t.Errorf("extract %.1f %.1f %.1f dB", a, b, c)
	}
	for _, e := range []Edit{{Op: "gain", Gain: 6, Lasso: lasso[:2]}, {Op: "denoise", Lasso: lasso}, {Op: "gain", Gain: 6, Lasso: [][2]float64{{1, 1}, {1, 2}, {1, 3}}}} {
		if _, err := e.Normalise(media.Format{Rate: rate, Channels: 1, Frames: int64(n)}); err == nil {
			t.Errorf("%+v is accepted", e)
		}
	}
}
