package music

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/media"
)

const rate = 44100

func pcm(t testing.TB, x []float64) *media.PCM {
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
	_ = w.Write(f)
	_ = w.Close()
	p, err := media.OpenPCM(path, rate, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// play adds a plucked note with four harmonics.
func play(x []float64, midi, t0, t1, a float64) {
	f := 440 * math.Pow(2, (midi-69)/12)
	for i := int(t0 * rate); i < min(len(x), int(t1*rate)); i++ {
		s := float64(i)/rate - t0
		env := min(1, s/0.005, (t1-t0-s)/0.01) * math.Exp(-1.5*s)
		for h := 1.0; h <= 4; h++ {
			x[i] += a / h * env * math.Sin(2*math.Pi*f*h*s)
		}
	}
}

// song repeats C G Am F, two beats per chord.
func song(bpm float64, bars int, transpose float64) []float64 {
	beat := 60 / bpm
	x := make([]float64, int(float64(bars*8)*beat*rate))
	for i := range bars * 8 {
		for _, n := range [][]float64{{48, 60, 64, 67}, {43, 59, 62, 67}, {45, 60, 64, 69}, {41, 60, 65, 69}}[i/2%4] {
			play(x, n+transpose, float64(i)*beat, float64(i+1)*beat, 0.06)
		}
	}
	return x
}

func describe(t *testing.T, x []float64) *Description {
	t.Helper()
	p := pcm(t, x)
	d, err := Describe(context.Background(), p, 0, p.Duration())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSong(t *testing.T) {
	t.Parallel()
	for _, bpm := range []float64{93, 120, 140} {
		d := describe(t, song(bpm, 4, 0))
		if math.Abs(d.Tempo.BPM-bpm) > 1 {
			t.Errorf("tempo %g: %+v", bpm, d.Tempo)
		}
		beat := 60 / bpm
		for _, b := range d.Tempo.Beats {
			if r := math.Mod(b+beat/2, beat) - beat/2; math.Abs(r) > 0.04 {
				t.Errorf("tempo %g: beat at %.3f is off by %.3f s", bpm, b, r)
			}
		}
		if d.Key.Name != "C major" || math.Abs(d.Key.Tuning) > 5 {
			t.Errorf("key %+v", d.Key)
		}
		got := []string{}
		for _, c := range d.Chords {
			got = append(got, c.Name)
		}
		want := slices.Repeat([]string{"C", "G", "Am", "F"}, 4)
		if !slices.Equal(got, want) {
			t.Errorf("chords %v", d.Chords)
		}
	}
}

func TestMelody(t *testing.T) {
	t.Parallel()
	tune := []int{60, 62, 64, 65, 67, 48, 84}
	x := make([]float64, rate*4)
	for i, n := range tune {
		play(x, float64(n)+0.1, 0.2+0.5*float64(i), 0.2+0.5*float64(i)+0.4, 0.2)
	}
	d := describe(t, x)
	if len(d.Notes) != len(tune) {
		t.Fatalf("%+v", d.Notes)
	}
	for i, n := range d.Notes {
		if n.MIDI != tune[i] || math.Abs(n.Cents-10) > 3 || math.Abs(n.T0-0.2-0.5*float64(i)) > 0.05 {
			t.Errorf("%+v, expected %d", n, tune[i])
		}
	}
}

func TestSections(t *testing.T) {
	t.Parallel()
	a := song(120, 4, 0) // 16 s
	b := make([]float64, len(a))
	for i := range 32 {
		play(b, 78+float64(i%2)*4, float64(i)*0.5, float64(i+1)*0.5, 0.1)
	}
	d := describe(t, slices.Concat(a, b, a))
	s := d.Sections
	if len(s) != 3 || s[0].Label != "A" || s[1].Label != "B" || s[2].Label != "A" ||
		math.Abs(s[1].T0-16) > 1.5 || math.Abs(s[2].T0-32) > 1.5 {
		t.Errorf("%+v", s)
	}
}

func TestRepetitionIsOneSection(t *testing.T) {
	t.Parallel()
	x := slices.Concat(make([]float64, 2*rate), song(120, 8, 0))
	if s := describe(t, x).Sections; len(s) != 1 {
		t.Errorf("%+v", s)
	}
}

func TestLoudness(t *testing.T) {
	t.Parallel()
	// EBU Tech 3341: a stereo 1 kHz sine at -23 dBFS reads -23 LUFS; one channel
	// alone is 3 dB less.
	x := make([]float64, 20*rate)
	for i := range x {
		x[i] = math.Pow(10, -23.0/20) * math.Sin(2*math.Pi*1000*float64(i)/rate)
	}
	l, err := analysis.Loudness(context.Background(), pcm(t, x), 0, 20)
	if err != nil || math.Abs(l+26) > 0.1 {
		t.Errorf("%f %v", l, err)
	}
}

func TestCompare(t *testing.T) {
	t.Parallel()
	a, b := pcm(t, song(120, 4, 0)), pcm(t, song(100, 4, 2))
	same, err := Compare(context.Background(), a, a)
	if err != nil || same.Harmony != 1 || len(same.Summary) != 1 {
		t.Errorf("%+v %v", same, err)
	}
	diff, err := Compare(context.Background(), a, b)
	if err != nil || diff.B.Key != "D major" || math.Abs(diff.B.BPM-100) > 1 || len(diff.Summary) < 2 {
		t.Errorf("%+v %v", diff, err)
	}
}

func TestNothingToHear(t *testing.T) {
	t.Parallel()
	for _, n := range []int{rate, 10 * rate} {
		d := describe(t, make([]float64, n))
		if len(d.Notes) != 0 || d.Key.Name != "unknown" || len(d.Chords) != 1 || d.Chords[0].Name != "N" {
			t.Errorf("%+v", d)
		}
	}
}

// progression plays one triad per bar of four beats.
func progression(bpm float64, names ...string) []float64 {
	beat := 60 / bpm
	x := make([]float64, int(float64(len(names)*4)*beat*rate))
	for i, name := range names {
		k := triad(name)
		third := 4.0
		if k >= 12 {
			third = 3
		}
		r := 60 + float64(k%12)
		for b := range 4 {
			t := float64(4*i+b) * beat
			for _, n := range []float64{r - 12, r, r + third, r + 7} {
				play(x, n, t, t+beat, 0.06)
			}
		}
	}
	return x
}

func TestKeyChange(t *testing.T) {
	t.Parallel()
	d := describe(t, progression(100, slices.Concat(
		slices.Repeat([]string{"Dm", "A#", "F", "C", "Dm", "A#", "Gm", "A"}, 2),
		[]string{"Em", "C", "G", "D", "Em", "C", "Am", "B", "Em"})...))
	if len(d.Keys) != 2 || d.Keys[0].Name != "D minor" || d.Keys[1].Name != "E minor" || math.Abs(d.Keys[1].T0-38.4) > 2.5 {
		t.Errorf("%+v", d.Keys)
	}
	if d.Key.Name != "D minor" {
		t.Errorf("%+v", d.Key)
	}
	if s := d.Sections; len(s) < 2 || s[0].Key != "D minor" || s[len(s)-1].Key != "E minor" {
		t.Errorf("%+v", s)
	}
}

func TestBorrowedChordsKeepTheKey(t *testing.T) {
	t.Parallel()
	for want, names := range map[string][]string{
		"A minor": {"Am", "F", "C", "G", "Am", "Dm", "E", "Am"},
		"G major": {"G", "Em", "C", "D", "G", "A", "D", "G"},
	} {
		d := describe(t, progression(110, slices.Repeat(names, 2)...))
		if d.Key.Name != want || len(d.Keys) != 1 {
			t.Errorf("%s: %+v", want, d.Keys)
		}
	}
}

func TestSectionsAreMeasured(t *testing.T) {
	t.Parallel()
	quiet, loud := song(90, 4, 0), song(140, 6, 2)
	for i := range quiet {
		quiet[i] /= 4
	}
	d := describe(t, slices.Concat(quiet, loud))
	s := d.Sections
	if len(s) != 2 {
		t.Fatalf("%+v", s)
	}
	if v := s[1].Loudness - s[0].Loudness; math.Abs(v-12) > 2 {
		t.Errorf("loudness differs by %f", v)
	}
	if math.Abs(s[0].BPM-90) > 1.5 || math.Abs(s[1].BPM-140) > 1.5 || s[0].Key != "C major" || s[1].Key != "D major" {
		t.Errorf("%+v", s)
	}
	if d.Range < 9 || d.Range > 15 {
		t.Errorf("range %f", d.Range)
	}
}

func TestNotesOnlyOfSingleVoice(t *testing.T) {
	t.Parallel()
	x := make([]float64, 20*rate)
	for i := range 40 {
		play(x, []float64{60, 64, 67, 72}[i%4], float64(i)*0.5, float64(i)*0.5+0.45, 0.2)
	}
	solo := describe(t, x)
	if len(solo.Notes) < 35 || solo.Voiced < singleVoice {
		t.Errorf("%d notes, voiced %f", len(solo.Notes), solo.Voiced)
	}
	if d := describe(t, song(120, 4, 0)); d.Voiced < singleVoice && len(d.Notes) != 0 {
		t.Errorf("%d notes, voiced %f", len(d.Notes), d.Voiced)
	}
}
