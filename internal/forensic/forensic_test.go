package forensic

import (
	"context"
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fogfish/spectre/internal/media"
)

const rate = 44100

// voice is modulated noise with gliding harmonics and a little background.
func voice(seconds float64, seed int64) []float64 {
	r := rand.New(rand.NewSource(seed))
	x := make([]float64, int(seconds*rate))
	y, phase := 0.0, 0.0
	for i := range x {
		t := float64(i) / rate
		y = 0.6*y + 0.4*r.NormFloat64()
		env := math.Pow(max(0, math.Sin(2*math.Pi*1.7*t)), 2)
		phase += 2 * math.Pi * (140 + 30*math.Sin(3*t)) / rate
		v := 0.0
		for h := 1.0; h < 20; h++ {
			v += math.Sin(h*phase) / h
		}
		x[i] = env*(0.1*v+0.04*y) + 0.002*r.NormFloat64()
	}
	return x
}

func hum(x []float64, hz, a float64) []float64 {
	y := slices.Clone(x)
	phase := 0.0
	for i := range y {
		phase += 2 * math.Pi * (hz + 0.02*math.Sin(float64(i)/rate/9)) / rate
		y[i] += a * math.Sin(phase)
	}
	return y
}

func pcm(t *testing.T, x []float64) *media.PCM {
	t.Helper()
	f := make([]float32, len(x))
	for i, v := range x {
		f[i] = float32(math.Round(max(-1, min(1, v))*32767) / 32768)
	}
	path := filepath.Join(t.TempDir(), "x.f32")
	w, err := media.CreatePCM(path)
	if err != nil {
		t.Fatal(err)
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

// coded passes audio through a real encoder.
func coded(t *testing.T, x []float64, ext string, args ...string) []float64 {
	t.Helper()
	dir := t.TempDir()
	b := media.WAVHeader(rate, 1, 16, int64(len(x)))
	for _, v := range x {
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(math.Round(max(-1, min(1, v))*32767))))
	}
	in, mid, out := filepath.Join(dir, "a.wav"), filepath.Join(dir, "b."+ext), filepath.Join(dir, "c.raw")
	if err := os.WriteFile(in, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("ffmpeg", slices.Concat([]string{"-v", "error", "-i", in}, args, []string{mid})...).CombinedOutput(); err != nil {
		t.Skipf("encoder is not available: %s", msg)
	}
	if msg, err := exec.Command("ffmpeg", "-v", "error", "-i", mid, "-ac", "1", "-f", "s16le", out).CombinedOutput(); err != nil {
		t.Fatalf("%s", msg)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	y := make([]float64, len(raw)/2)
	for i := range y {
		y[i] = float64(int16(binary.LittleEndian.Uint16(raw[2*i:]))) / 32767
	}
	return y
}

func examine(t *testing.T, x []float64, declared string) (*Report, map[string][]float64) {
	t.Helper()
	r, err := Examine(context.Background(), pcm(t, x), declared)
	if err != nil {
		t.Fatal(err)
	}
	at := map[string][]float64{}
	for _, f := range r.Findings {
		at[f.Title] = append(at[f.Title], (f.T0+f.T1)/2)
	}
	return r, at
}

func cut(x []float64, t0, t1 float64) []float64 {
	return slices.Concat(x[:int(t0*rate)], x[int(t1*rate):])
}

func TestCleanRecording(t *testing.T) {
	if testing.Short() {
		t.Skip("TestCodecs runs the same code")
	}
	for name, x := range map[string][]float64{"voice": voice(20, 1), "hum": hum(voice(20, 2), 50, 0.01), "silence": make([]float64, 20*rate), "short": voice(0.3, 1), "empty": nil} {
		if r, _ := examine(t, x, "pcm_s16le"); len(r.Findings) != 0 || r.Codec != nil {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestCodecs(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	x := voice(16, 3)
	for _, c := range []struct {
		name, want, ext string
		args            []string
	}{
		{"mp3 128", "MP3", "mp3", []string{"-c:a", "libmp3lame", "-b:a", "128k"}},
		{"mp3 192", "MP3", "mp3", []string{"-c:a", "libmp3lame", "-b:a", "192k"}},
		{"aac 128", "AAC", "m4a", []string{"-c:a", "aac", "-b:a", "128k"}},
		{"aac 192", "AAC", "m4a", []string{"-c:a", "aac", "-b:a", "192k"}},
		{"vorbis", "Vorbis", "ogg", []string{"-ac", "2", "-strict", "-2", "-c:a", "vorbis"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if testing.Short() && c.name != "mp3 128" {
				t.Skip("one codec is enough to find data races")
			}
			y := coded(t, x, c.ext, c.args...)
			if testing.Short() {
				examine(t, cut(y, 7.0123, 9.05), "pcm_s16le")
				return
			}
			r, at := examine(t, y, "pcm_s16le")
			if r.Codec == nil || r.Codec.Name != c.want || r.Codec.Expected || len(at["Frame grid shift"]) != 0 {
				t.Fatalf("%+v %+v", r.Codec, at)
			}
			// 2 s are cut after coding.
			_, at = examine(t, cut(y, 7.0123, 9.05), "pcm_s16le")
			if s := at["Frame grid shift"]; len(s) != 1 || math.Abs(s[0]-7.0123) > 0.06 {
				t.Errorf("cut at 7.012, found %+v", at)
			}
		})
	}
}

func TestMainsPhase(t *testing.T) {
	if testing.Short() {
		t.Skip("TestCodecs runs the same code")
	}
	x := hum(voice(40, 4), 50, 0.01)
	// 1.006 s are 50.3 periods.
	_, at := examine(t, cut(x, 18, 19.006), "")
	if s := at["Jump of mains phase"]; len(s) != 1 || math.Abs(s[0]-18) > 0.2 {
		t.Errorf("%+v", at)
	}
}

func TestCopy(t *testing.T) {
	if testing.Short() {
		t.Skip("TestCodecs runs the same code")
	}
	x := voice(20, 5)
	copy(x[14*rate+77:], x[3*rate:3*rate+rate/2])
	r, at := examine(t, x, "")
	s := at["Copied passage"]
	if len(s) != 1 || math.Abs(s[0]-14.25) > 0.01 {
		t.Fatalf("%+v", at)
	}
	for _, f := range r.Findings {
		if f.Kind == "copy" && math.Abs(f.T1-f.T0-0.5) > 0.001 {
			t.Errorf("%+v", f)
		}
	}
}

func TestBackground(t *testing.T) {
	if testing.Short() {
		t.Skip("TestCodecs runs the same code")
	}
	x := voice(24, 6)
	r := rand.New(rand.NewSource(9))
	for i := 12 * rate; i < len(x); i++ {
		x[i] += 0.008 * r.NormFloat64()
	}
	_, at := examine(t, x, "")
	if s := at["Background changes"]; len(s) != 1 || math.Abs(s[0]-12) > 0.5 {
		t.Errorf("%+v", at)
	}
}
