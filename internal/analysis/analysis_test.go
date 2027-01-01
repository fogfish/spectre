package analysis

import (
	"context"
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

const rate = 48000

func pcm(t testing.TB, ch int, x []float64) *media.PCM {
	t.Helper()
	raw := make([]byte, 0, 4*len(x))
	for _, v := range x {
		// 16 bit quantisation as in ordinary recordings
		v = max(-1, min(32767.0/32768, math.Round(v*32768)/32768))
		raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(float32(v)))
	}
	path := filepath.Join(t.TempDir(), "x.f32")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := media.OpenPCM(path, rate, ch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// noise is low-passed noise around -30 dBFS.
func noise(seconds float64) []float64 {
	r := rand.New(rand.NewSource(1))
	x := make([]float64, int(seconds*rate))
	y := 0.0
	for i := range x {
		y = 0.7*y + 0.3*r.NormFloat64()
		x[i] = 0.05 * y
	}
	return x
}

// beat is music-like: a decaying chord every half a second over noise.
func beat(seconds float64) []float64 {
	x := noise(seconds)
	for i := range x {
		t := math.Mod(float64(i)/rate, 0.5)
		n := int(float64(i) / rate * 2)
		f := 220 * math.Pow(2, float64((n*5)%12)/12)
		env := math.Min(1, t/0.003) * math.Exp(-t*8)
		x[i] = 0.2*x[i] + 0.25*env*(math.Sin(2*math.Pi*f*t)+0.5*math.Sin(4*math.Pi*f*t))
	}
	return x
}

func analyze(t testing.TB, p *media.PCM) *Report {
	t.Helper()
	r, err := Analyze(context.Background(), p, 0.5, func(float64) {})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func sine(x []float64, f, a, t0, t1 float64) {
	for i := int(t0 * rate); i < int(t1*rate); i++ {
		// 10 ms fades avoid a click
		s := float64(i) / rate
		fade := min(1, (s-t0)/0.01, (t1-s)/0.01)
		x[i] += a * fade * math.Sin(2*math.Pi*f*s)
	}
}

func TestCleanSignalsHaveNoFindings(t *testing.T) {
	t.Parallel()
	full := make([]float64, 5*rate) // a clean sine that touches full scale
	for i := range full {
		full[i] = math.Sin(2 * math.Pi * (220 + 400*float64(i)/rate) * float64(i) / rate)
	}
	for name, x := range map[string][]float64{"noise": noise(30), "beat": beat(30), "sweep": full} {
		for _, f := range analyze(t, pcm(t, 1, x)).Findings {
			// The sweep is genuinely narrowband and moving, events are fair.
			if name == "sweep" && (f.Kind == "event" || f.Kind == "bandlimit") {
				continue
			}
			t.Errorf("%s: unexpected %+v", name, f)
		}
	}
}

func TestDetectors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind string
		mk         func() []float64
		t0, t1     float64
		f          float64 // a frequency inside of the finding
	}{
		{"event", "event", func() []float64 { x := beat(20); sine(x, 9000, 0.02, 12, 13); return x }, 12, 13, 9000},
		{"tone", "tone", func() []float64 { x := beat(20); sine(x, 15734, 0.002, 0, 20); return x }, 0, 20, 15734},
		{"hum", "hum", func() []float64 {
			x := noise(20)
			for _, h := range []float64{1, 2, 3} {
				sine(x, 50*h, 0.03/h, 0, 20)
			}
			return x
		}, 0, 20, 100},
		{"click", "click", func() []float64 { x := beat(20); x[7*rate+1234] += 0.6; return x }, 7.02, 7.03, 1000},
		{"dropout", "dropout", func() []float64 {
			x := noise(20)
			clear(x[5*rate : 5*rate+rate/20])
			return x
		}, 5, 5.05, 1000},
		{"clipping", "clipping", func() []float64 {
			x := beat(20)
			for i := 8 * rate; i < 9*rate; i++ {
				x[i] = max(-0.6, min(0.6, 6*x[i]))
			}
			return x
			// The last chord decays below the ceiling at 8.65 s.
		}, 8, 8.65, 1000},
		{"silence", "silence", func() []float64 { x := noise(20); clear(x[10*rate : 13*rate]); return x }, 10, 13, 1000},
		{"burst", "burst", func() []float64 {
			x := noise(20)
			for i := 15 * rate; i < 15*rate+rate/2; i++ {
				x[i] *= 12
			}
			return x
		}, 15, 15.5, 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := analyze(t, pcm(t, 1, c.mk()))
			n, hit := 0, false
			for _, f := range r.Findings {
				if f.Kind != c.kind {
					continue
				}
				n++
				if math.Abs(f.T0-c.t0) < 0.15 && math.Abs(f.T1-c.t1) < 0.15 && f.F0 <= c.f && f.F1 >= c.f {
					hit = true
				}
			}
			// The clipped second is also 6 times louder: events are fair there.
			if !hit || n > 2 || (c.kind != "clipping" && len(r.Findings) > n+2) {
				t.Errorf("hit=%v count=%d all=%+v", hit, n, r.Findings)
			}
		})
	}
}

func TestStereoDetectors(t *testing.T) {
	t.Parallel()
	m := noise(6)
	x := make([]float64, 2*len(m))
	for i, v := range m {
		x[2*i], x[2*i+1] = v+0.02, -0.25*v
	}
	r := analyze(t, pcm(t, 2, x))
	kinds := map[string]bool{}
	for _, f := range r.Findings {
		kinds[f.Kind] = true
	}
	if !kinds["phase"] || !kinds["dc"] || !kinds["balance"] {
		t.Errorf("%+v", r)
	}
}

func TestBandLimit(t *testing.T) {
	t.Parallel()
	x := noise(10)
	h := dsp.BandFilter([]dsp.Range{{Lo: 0, Hi: 16000}}, rate, 1023)
	y := make([]float64, len(x))
	for i := 1023; i < len(x); i++ {
		for k, v := range h {
			y[i] += v * x[i-k]
		}
	}
	for _, f := range analyze(t, pcm(t, 1, y)).Findings {
		if f.Kind == "bandlimit" && math.Abs(f.F0-16000) < 400 {
			return
		}
	}
	t.Error("band limit is not found")
}

func TestSpectrogramAndWaveform(t *testing.T) {
	t.Parallel()
	x := make([]float64, 10*rate)
	sine(x, 3000, 0.5, 4, 5)
	p := pcm(t, 1, x)
	v := View{T0: 0, T1: 10, Cols: 100, NFFT: 2048, Channel: "mix"}
	m, err := Spectrogram(context.Background(), p, v)
	if err != nil {
		t.Fatal(err)
	}
	db := func(col int) float64 { return float64(m[col*1025+128])/QScale - QFloor }
	if d := db(45); math.Abs(d+6) > 0.5 {
		t.Errorf("tone level %f", d)
	}
	if d := db(30); d > -100 {
		t.Errorf("silence level %f", d)
	}
	w, err := Waveform(context.Background(), p, v)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(float64(w[45*3+1])-0.5) > 0.01 || w[30*3+1] != 0 {
		t.Error("waveform is wrong")
	}
}

func TestDegenerateInputs(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 100, 5000} {
		analyze(t, pcm(t, 1, make([]float64, n)))
	}
}

func BenchmarkAnalyzeMinute(b *testing.B) {
	p := pcm(b, 1, beat(60))
	for b.Loop() {
		analyze(b, p)
	}
}
