package music

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/media"
)

// Band is the level of a frequency range.
type Band struct {
	Hz    float64 `json:"hz"`    // centre
	Level float64 `json:"level"` // dBFS
}

// Bands sums the average spectrum into octave fractions around 1 kHz.
func Bands(a *analysis.Average, fraction int) []Band {
	out := []Band{}
	half := math.Pow(2, 0.5/float64(fraction))
	nyq := a.Hz * float64(len(a.Mean)-1)
	for i := -5 * fraction; ; i++ {
		f := 1000 * math.Pow(2, float64(i)/float64(fraction))
		if f*half > nyq {
			return out
		}
		s := 0.0
		lo, hi := int(math.Ceil(f/half/a.Hz)), int(math.Ceil(f*half/a.Hz))
		for k := lo; k < hi; k++ {
			s += math.Pow(10, a.Mean[k]/10)
		}
		// 1.5 is the noise bandwidth of the Hann window.
		out = append(out, Band{round(f, 1), round(10*math.Log10(s/1.5+1e-14), 1)})
	}
}

// Side is one of the recordings compared.
type Side struct {
	Loudness float64     `json:"lufs"`
	Range    float64     `json:"lra"` // loudness range, LU
	BPM      float64     `json:"bpm"`
	Key      string      `json:"key"`
	Width    float64     `json:"width"` // side to mid level, dB; -120 is mono
	Chroma   [12]float64 `json:"chroma"`
	Sections []Section   `json:"sections"`
}

// Comparison of recording A with the reference B.
type Comparison struct {
	A Side `json:"a"`
	B Side `json:"b"`
	// Balance is A minus B per third octave at equal loudness, dB.
	Balance []Band `json:"balance"`
	// Harmony is the correlation of pitch class profiles, 1 is equal.
	Harmony float64  `json:"harmony"`
	Summary []string `json:"summary"`
}

func side(ctx context.Context, p *media.PCM) (s Side, bands []Band, err error) {
	t1 := min(p.Duration(), MaxRange)
	d, err := Describe(ctx, p, 0, t1)
	if err != nil {
		return s, nil, err
	}
	v := analysis.View{T1: t1, NFFT: fftSize(p.Rate, 0.17), Window: "hann", Channel: "mix"}
	mid, err := analysis.Spectrum(ctx, p, v)
	if err != nil {
		return s, nil, err
	}
	s = Side{Loudness: d.Loudness, Range: d.Range, Sections: d.Sections, BPM: d.Tempo.BPM, Key: d.Key.Name, Width: -120, Chroma: d.Chroma}
	if p.Channels == 2 {
		v.Channel = "side"
		e, err := analysis.Spectrum(ctx, p, v)
		if err != nil {
			return s, nil, err
		}
		s.Width = round(max(-120, total(e)-total(mid)), 1)
	}
	return s, Bands(mid, 3), nil
}

func total(a *analysis.Average) float64 {
	s := 0.0
	for _, v := range a.Mean {
		s += math.Pow(10, v/10)
	}
	return 10 * math.Log10(s+1e-14)
}

// Compare measures how A differs from the reference B.
func Compare(ctx context.Context, a, b *media.PCM) (*Comparison, error) {
	c := &Comparison{Balance: []Band{}, Summary: []string{}}
	sa, ba, err := side(ctx, a)
	if err != nil {
		return nil, err
	}
	sb, bb, err := side(ctx, b)
	if err != nil {
		return nil, err
	}
	c.A, c.B = sa, sb
	c.Harmony = round(correlation(sa.Chroma[:], sb.Chroma[:]), 2)
	say := func(format string, v ...any) { c.Summary = append(c.Summary, fmt.Sprintf(format, v...)) }
	word := func(x float64, more, less string) string {
		if x > 0 {
			return fmt.Sprintf("%.1f dB %s", x, more)
		}
		return fmt.Sprintf("%.1f dB %s", -x, less)
	}
	shift := sa.Loudness - sb.Loudness
	if math.Abs(shift) >= 1 {
		say("A is %s than B", word(shift, "louder", "quieter"))
	}
	if d := sa.Range - sb.Range; math.Abs(d) >= 2 {
		say("Loudness range is %.1f LU, the reference has %.1f LU", sa.Range, sb.Range)
	}
	// Third octaves are summarised in regions with familiar names.
	regions := []struct {
		name   string
		lo, hi float64
		sum, n float64
	}{{name: "bass (below 250 Hz)", hi: 250}, {name: "low mid (250 Hz to 1 kHz)", lo: 250, hi: 1000},
		{name: "high mid (1 to 4 kHz)", lo: 1000, hi: 4000}, {name: "treble (above 4 kHz)", lo: 4000, hi: 1e9}}
	for i := range min(len(ba), len(bb)) {
		// Bands that are silent in both recordings carry no information.
		if max(ba[i].Level, bb[i].Level) < -100 {
			continue
		}
		d := round(ba[i].Level-bb[i].Level-shift, 1)
		c.Balance = append(c.Balance, Band{ba[i].Hz, d})
		for k := range regions {
			if r := &regions[k]; ba[i].Hz >= r.lo && ba[i].Hz < r.hi {
				r.sum, r.n = r.sum+d, r.n+1
			}
		}
	}
	for _, r := range regions {
		if d := r.sum / max(r.n, 1); math.Abs(d) >= 2 {
			say("At equal loudness A has %s in the %s", word(d, "more", "less"), r.name)
		}
	}
	if sa.BPM > 0 && sb.BPM > 0 && math.Abs(sa.BPM-sb.BPM) > 1 {
		say("Tempo is %.1f BPM, the reference has %.1f BPM", sa.BPM, sb.BPM)
	}
	if sa.Key != sb.Key {
		say("Key is %s, the reference is in %s", sa.Key, sb.Key)
	}
	if d := sa.Width - sb.Width; math.Abs(d) >= 3 {
		say("The stereo image is %s than in the reference", strings.SplitN(word(d, "wider", "narrower"), "dB ", 2)[1])
	}
	if len(c.Summary) == 0 {
		say("No notable difference in loudness, dynamics, balance, tempo, key and width")
	}
	return c, nil
}
