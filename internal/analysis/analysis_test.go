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

func TestLinesShowTonesAndHideSteps(t *testing.T) {
	t.Parallel()
	x := noise(10)
	sine(x, 3000, 0.01, 0, 10)
	for i := 5 * rate; i < 5*rate+rate/4; i++ {
		x[i] *= 10 // a broadband thump
	}
	p, v := pcm(t, 1, x), View{T1: 10, Cols: 200, NFFT: 2048, Window: "hann", Channel: "mix"}
	m, err := Spectrogram(context.Background(), p, v)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Lines(context.Background(), m, p, v)
	if err != nil {
		t.Fatal(err)
	}
	const bins = 1025
	at := func(c, k int) float64 { return float64(l[c*bins+k]) }
	if tone := at(50, 128); tone < 12 {
		t.Errorf("tone %f dB", tone)
	}
	quiet, thump := 0.0, 0.0
	for k := 300; k < 800; k++ {
		quiet += at(50, k) / 500
		thump += at(102, k) / 500
	}
	if math.Abs(quiet) > 1.5 || math.Abs(thump) > 1.5 {
		t.Errorf("noise %f dB, thump %f dB", quiet, thump)
	}
	// The same numbers are in web/test.
	q, out := make([]byte, 100), make([]float32, 100)
	for i := range q {
		q[i] = byte(i)
	}
	q[50] = 220
	flatten(q, out)
	if out[0] != float32((0-10)/QScale) || math.Abs(float64(out[50])-169/QScale) > 1e-5 || out[99] != float32((99-89)/QScale) {
		t.Errorf("%v %v %v", out[0], out[50]*QScale, out[99]*QScale)
	}
}

func TestDegenerateInputs(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 100, 5000} {
		analyze(t, pcm(t, 1, make([]float64, n)))
	}
}

// engine adds a series of ten harmonics whose fundamental follows f.
func engine(x []float64, a, t0, t1 float64, f func(t float64) float64) {
	phase := 0.0
	for i := int(t0 * rate); i < int(t1*rate); i++ {
		s := float64(i) / rate
		phase += 2 * math.Pi * f(s) / rate
		for h := 1.0; h <= 10; h++ {
			x[i] += a * min(1, (s-t0)/0.1, (t1-s)/0.1) * math.Sin(h*phase+h*h) / math.Sqrt(h)
		}
	}
}

func vehicle(t *testing.T, x []float64) []Finding {
	t.Helper()
	var out []Finding
	for _, f := range analyze(t, pcm(t, 1, x)).Findings {
		if f.Kind == "vehicle" {
			out = append(out, f)
		}
	}
	return out
}

func TestVehicleEngine(t *testing.T) {
	t.Parallel()
	x := noise(30)
	engine(x, 0.02, 10, 20, func(t float64) float64 { return 38 + 1.5*(t-10) })
	f := vehicle(t, x)
	if len(f) != 1 || math.Abs(f[0].T0-10) > 0.6 || math.Abs(f[0].T1-20) > 0.6 || f[0].F0 > 38 || f[0].F1 < 300 {
		t.Errorf("%+v", f)
	}
}

func TestVehiclePassingBy(t *testing.T) {
	t.Parallel()
	const v, near, at = 30.0, 15.0, 15.0 // m/s, m, s
	// Noise of tyres alone.
	quiet, x := noise(30), noise(30)
	for i := range x {
		d := math.Hypot(near, v*(float64(i)/rate-at))
		x[i] = 0.1*quiet[i] + 1.5*near/d*x[i]
	}
	f := vehicle(t, x)
	if len(f) != 1 || f[0].T0 > at || f[0].T1 < at {
		t.Errorf("noise: %+v", f)
	}

	// An engine with Doppler shift.
	x, phase := noise(30), 0.0
	for i := range x {
		s := float64(i)/rate - at
		d := math.Hypot(near, v*s)
		phase += 2 * math.Pi * 80 / (1 + v*v*s/d/soundSpeed) / rate
		x[i] *= 0.05
		for h := 1.0; h <= 10; h++ {
			x[i] += 0.05 * near / d * math.Sin(h*phase+h*h)
		}
	}
	tr, err := harmonicTrack(context.Background(), pcm(t, 1, x))
	if err != nil {
		t.Fatal(err)
	}
	// The pitch has not settled completely: the estimate is a lower bound.
	if got, ok := tr.doppler(0, len(tr.f)); !ok || got < 0.75*v || got > 1.05*v {
		t.Errorf("speed %.1f m/s %v", got, ok)
	}
	if f = vehicle(t, x); len(f) != 1 || f[0].Title != "Vehicle passing by" {
		t.Errorf("engine: %+v", f)
	}
}

func TestBassLineAndHumAreNotVehicles(t *testing.T) {
	t.Parallel()
	// Notes of 3 s, tuned 30 cents away from the concert pitch.
	x, notes := noise(36), []float64{0, 3, 5, 7, 3, 10}
	for i := range 12 {
		f := 56 * math.Pow(2, notes[i%len(notes)]/12)
		engine(x, 0.02, 3*float64(i), 3*float64(i+1), func(float64) float64 { return f })
	}
	if f := vehicle(t, x); len(f) != 0 {
		t.Errorf("bass: %+v", f)
	}
	x = noise(20)
	engine(x, 0.02, 0, 20, func(float64) float64 { return 50 })
	if f := vehicle(t, x); len(f) != 0 {
		t.Errorf("hum: %+v", f)
	}
}

// talk adds syllables of 0.2 s whose pitch rises and falls around f, with a
// short stop after each and a pause after every eighth.
func talk(x []float64, a, t0, t1, f float64) {
	phase := 0.0
	for i := int(t0 * rate); i < int(t1*rate); i++ {
		s := float64(i)/rate - t0
		n, u := int(s/0.25), math.Mod(s, 0.25)/0.2
		if u >= 1 || n%9 == 8 {
			continue
		}
		bend := 2 * math.Sin(2*math.Pi*u+float64(n)) // semitones
		phase += 2 * math.Pi * f * math.Pow(2, bend/12) / rate
		for h := 1.0; h <= 10; h++ {
			x[i] += a * math.Sin(math.Pi*u) * math.Sin(h*phase+h*h) / math.Sqrt(h)
		}
	}
}

func TestSpeechIsNotVehicle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	x := noise(20)
	talk(x, 0.05, 2, 18, 120)
	p := pcm(t, 1, x)
	v, err := voiceOf(ctx, p, 2, 18)
	if err != nil || !v.speech() || math.Abs(v.pitch-120) > 8 {
		t.Errorf("voice: %+v %v", v, err)
	}
	// The series found by an eager scan is dropped only if it is the voice.
	tr := &track{dt: 1, f: make([]float64, 20)}
	for _, c := range []struct {
		series float64
		want   bool
	}{{120, true}, {90, false}, {40, false}} {
		for i := range tr.f {
			tr.f[i] = c.series
		}
		if got, err := tr.spoken(ctx, p, Finding{T0: 2, T1: 18}); err != nil || got != c.want {
			t.Errorf("series of %.0f Hz: spoken %v, %v", c.series, got, err)
		}
	}

	// Engines in the range of a voice: steady, and changing speed.
	for name, f := range map[string]func(float64) float64{
		"steady": func(float64) float64 { return 110 },
		"revs":   func(t float64) float64 { return 110 + 15*math.Sin(2*math.Pi*t/6) },
	} {
		x := noise(20)
		engine(x, 0.05, 2, 18, f)
		if v, err := voiceOf(ctx, pcm(t, 1, x), 2, 18); err != nil || v.speech() || v.voiced < 0.9 {
			t.Errorf("%s: %+v %v", name, v, err)
		}
	}

	// A motor that runs under speech is still found.
	x = noise(20)
	engine(x, 0.03, 2, 18, func(float64) float64 { return 38 })
	talk(x, 0.03, 2, 18, 120)
	if f := vehicle(t, x); len(f) == 0 {
		t.Error("engine under speech is lost")
	}
}

// chord adds notes with five overtones each.
func chord(x []float64, a, t0, t1 float64, notes ...float64) {
	for _, f := range notes {
		for h := 1.0; h <= 5; h++ {
			sine(x, h*f, a/h, t0, t1)
		}
	}
}

func TestVehicleHorn(t *testing.T) {
	t.Parallel()
	x := noise(30)
	for _, at := range []float64{10, 11, 12.5} {
		chord(x, 0.03, at, at+0.4, 392, 494)
	}
	f := vehicle(t, x)
	if len(f) != 1 || f[0].Title != "Vehicle horn, 3 beeps" || math.Abs(f[0].T0-10) > 0.2 || math.Abs(f[0].T1-12.9) > 0.2 {
		t.Errorf("%+v", f)
	}
	// A tune of chords in the same range.
	x = noise(30)
	for i, n := range []float64{0, 2, 5, 7, 4, 9, 2, 5} {
		f := 294 * math.Pow(2, n/12)
		chord(x, 0.03, 5+2*float64(i), 6.5+2*float64(i), f, 1.26*f)
	}
	if f = vehicle(t, x); len(f) != 0 {
		t.Errorf("music: %+v", f)
	}
	// A short cry has one note.
	x = noise(20)
	chord(x, 0.03, 10, 10.3, 450)
	if f = vehicle(t, x); len(f) != 0 {
		t.Errorf("cry: %+v", f)
	}
}

func TestAircraftFlyingOver(t *testing.T) {
	t.Parallel()
	const v, near, at = 90.0, 900.0, 20.0 // m/s, m, s
	x, steady := noise(40), noise(40)
	phase := 0.0
	for i := range x {
		s := float64(i)/rate - at
		phase += 2 * math.Pi * 1500 / (1 + v*v*s/math.Hypot(near, v*s)/soundSpeed) / rate
		x[i] += 0.01 * math.Sin(phase)
		steady[i] += 0.01 * math.Sin(2*math.Pi*1500*float64(i)/rate)
	}
	f := vehicle(t, x)
	if len(f) != 1 || f[0].Title != "Possible aircraft flying over" || f[0].T0 > at || f[0].T1 < at {
		t.Errorf("%+v", f)
	}
	if f = vehicle(t, steady); len(f) != 0 {
		t.Errorf("steady: %+v", f)
	}
}

// glide adds a tone whose pitch follows f.
func glide(x []float64, a, t0, t1 float64, f func(t float64) float64) {
	phase := 0.0
	for i := int(t0 * rate); i < int(t1*rate); i++ {
		s := float64(i) / rate
		phase += 2 * math.Pi * f(s) / rate
		x[i] += a * min(1, (s-t0)/0.5, (t1-s)/0.5) * math.Sin(phase)
	}
}

func TestPropellerFlyingOver(t *testing.T) {
	t.Parallel()
	// A faint drone without overtones, as of a propeller far away.
	const v, near, at = 80.0, 2000.0, 45.0 // m/s, m, s
	x := noise(90)
	glide(x, 0.003, 5, 85, func(s float64) float64 {
		s -= at
		return 103 / (1 + v*v*s/math.Hypot(near, v*s)/soundSpeed)
	})
	f := vehicle(t, x)
	if len(f) != 1 || f[0].Title != "Possible aircraft flying over" || f[0].T0 > at || f[0].T1 < at || f[0].F1 > 250 {
		t.Errorf("%+v", f)
	}
	// A short whine or engine within the drone does not hide it.
	glide(x, 0.01, 41, 49, func(s float64) float64 { return 1500 - 20*(s-41) })
	engine(x, 0.01, 60, 65, func(float64) float64 { return 40 })
	drones := 0
	for _, f := range vehicle(t, x) {
		if f.Title == "Possible aircraft flying over" && f.T1-f.T0 > 20 {
			drones++
		}
	}
	if drones != 1 {
		t.Errorf("%d drones under other sounds", drones)
	}
	for name, pitch := range map[string]func(float64) float64{
		"steady":  func(float64) float64 { return 103 },
		"rising":  func(s float64) float64 { return 95 + 0.2*s },
		"wobbles": func(s float64) float64 { return 110 - 0.1*s + 4*math.Sin(2*math.Pi*s/15) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := noise(90)
			glide(x, 0.003, 5, 85, pitch)
			for _, f := range vehicle(t, x) {
				if f.Title == "Possible aircraft flying over" {
					t.Errorf("%+v", f)
				}
			}
		})
	}
}

func BenchmarkAnalyzeMinute(b *testing.B) {
	p := pcm(b, 1, beat(60))
	for b.Loop() {
		analyze(b, p)
	}
}
