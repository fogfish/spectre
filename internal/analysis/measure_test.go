package analysis

import (
	"context"
	"math"
	"testing"

	"github.com/fogfish/spectre/internal/dsp"
)

func TestSpectrumIsCalibrated(t *testing.T) {
	t.Parallel()
	x := make([]float64, 10*rate)
	for i := range x {
		x[i] = 0.1 * math.Sin(2*math.Pi*3000*float64(i)/rate)
	}
	white := noise(10)
	sum := 0.0
	for i := range white {
		sum += white[i] * white[i]
	}
	v := View{T1: 10, NFFT: 2048, Window: "hann", Channel: "mix"}
	a, err := Spectrum(context.Background(), pcm(t, 1, x), v)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(a.Mean[128]+20) > 0.1 || math.Abs(a.Max[128]+20) > 0.1 || math.Abs(a.Median[128]+20) > 0.1 {
		t.Errorf("tone %f %f %f", a.Mean[128], a.Max[128], a.Median[128])
	}
	a, err = Spectrum(context.Background(), pcm(t, 1, white), v)
	if err != nil {
		t.Fatal(err)
	}
	// Power of noise follows from the bins and the noise bandwidth; a sine of
	// 0 dBFS has the power 1/2.
	total := 0.0
	for _, m := range a.Mean {
		total += math.Pow(10, m/10) / 1.5 / 2
	}
	if d := dsp.DB(total) - dsp.DB(sum/float64(len(white))); math.Abs(d) > 0.1 {
		t.Errorf("noise power differs by %f dB", d)
	}
	// The median of exponentially distributed power is ln 2 of its mean.
	if d := a.Median[300] - a.Mean[300]; math.Abs(d-dsp.DB(math.Ln2)) > 0.6 {
		t.Errorf("median %f dB from mean", d)
	}
}

func TestPeakBiasMatchesAggregation(t *testing.T) {
	t.Parallel()
	p := pcm(t, 1, noise(60))
	a, err := Spectrum(context.Background(), p, View{T1: 60, NFFT: 1024, Channel: "mix"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cols := range []int{60, 600} {
		m, err := Spectrogram(context.Background(), p, View{T1: 60, Cols: cols, NFFT: 1024, Channel: "mix"})
		if err != nil {
			t.Fatal(err)
		}
		s := 0.0
		for c := range cols {
			s += float64(m[c*513+200])/QScale - QFloor - a.Median[200]
		}
		s /= float64(cols)
		if b := PeakBias(60 * rate / float64(cols) / 512); math.Abs(s-b) > 1 {
			t.Errorf("%d columns: measured %f, predicted %f dB", cols, s, b)
		}
	}
}

func TestMainsFollowsDrift(t *testing.T) {
	t.Parallel()
	x := noise(60)
	phase := 0.0
	hz := func(t float64) float64 { return 60 + 0.05*math.Sin(2*math.Pi*t/60) }
	for i := range x {
		phase += 2 * math.Pi * hz(float64(i)/rate) / rate
		x[i] += 0.003*math.Sin(phase) + 0.002*math.Sin(2*phase)
	}
	m, err := Mains(context.Background(), pcm(t, 1, x), 0)
	if err != nil || m.Nominal != 60 || len(m.Points) < 50 {
		t.Fatalf("%+v %v", m, err)
	}
	for _, p := range m.Points {
		if math.Abs(p.Hz-hz(p.T)) > 0.01 || p.SNR < 10 {
			t.Errorf("%+v, expected %f", p, hz(p.T))
		}
	}
}

func TestSimilarFindsBuriedCopies(t *testing.T) {
	t.Parallel()
	x := noise(40)
	chirp := func(at, a float64) {
		for i := range rate / 2 {
			s := float64(i) / rate
			x[int(at*rate)+i] += a * math.Sin(math.Pi*s*2) * math.Sin(2*math.Pi*(3000*s+1000*math.Sin(2*math.Pi*3*s)/(6*math.Pi)))
		}
	}
	chirp(5, 0.05)
	chirp(17.3, 0.02)
	chirp(31.1, 0.01)
	sine(x, 3200, 0.05, 24, 24.5) // same band, other shape
	p := pcm(t, 1, x)
	m, err := Similar(context.Background(), p, View{T0: 5, T1: 5.5, Channel: "mix"}, 1500, 4500, 0.6)
	if err != nil || len(m) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	if math.Abs(m[0].T0-17.3) > 0.05 || math.Abs(m[1].T0-31.1) > 0.05 {
		t.Errorf("%+v", m)
	}
	if _, err := Similar(context.Background(), p, View{T0: 10, T1: 10.5, Channel: "mix"}, 1500, 4500, 0.6); err == nil {
		t.Error("plain noise is accepted as a pattern")
	}
}
