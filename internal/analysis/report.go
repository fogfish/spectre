package analysis

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/fogfish/spectre/internal/media"
)

// Finding is an unusual feature located in time and frequency.
type Finding struct {
	ID       int     `json:"id"`
	Kind     string  `json:"kind"`
	Title    string  `json:"title"`
	Detail   string  `json:"detail"`
	Severity float64 `json:"severity"` // 0..1
	T0       float64 `json:"t0"`
	T1       float64 `json:"t1"`
	F0       float64 `json:"f0"`
	F1       float64 `json:"f1"`
}

// Stats are global measurements. Levels are in dBFS.
type Stats struct {
	Peak    float64   `json:"peak"`
	RMS     float64   `json:"rms"`
	Crest   float64   `json:"crest"`
	DC      []float64 `json:"dc"`
	Balance float64   `json:"balance"` // left minus right, dB
	Corr    float64   `json:"corr"`    // left/right correlation
	LUFS    float64   `json:"lufs"`    // integrated loudness, -70 for silence
}

// Report is the outcome of analysis.
type Report struct {
	Sensitivity float64   `json:"sensitivity"`
	Stats       Stats     `json:"stats"`
	Findings    []Finding `json:"findings"`
	// Omitted counts findings dropped per kind because of maxPerKind.
	Omitted map[string]int `json:"omitted,omitempty"`
	// Birds is the least score accepted by the latest search for birds, 0 if
	// there was none. Analyze does not search for them.
	Birds float64 `json:"birds,omitempty"`
}

// Replace puts findings of one kind in place of the former ones.
func (r *Report) Replace(kind string, list []Finding) {
	all := slices.DeleteFunc(slices.Clone(r.Findings), func(f Finding) bool { return f.Kind == kind })
	before := r.Omitted
	r.Findings, r.Omitted = limit(append(all, list...))
	for k, n := range before {
		if k != kind {
			r.Omitted[k] = n
		}
	}
}

const maxPerKind = 150

// Kinds lists what can be found; birds are searched separately.
var Kinds = []string{"clipping", "click", "dropout", "silence", "hum", "tone", "bandlimit",
	"vehicle", "event", "burst", "phase", "balance", "dc", "bird"}

// Analyze runs all detectors. Sensitivity is 0..1, 0.5 is the default.
func Analyze(ctx context.Context, p *media.PCM, sensitivity float64, progress func(float64)) (*Report, error) {
	sensitivity = max(0, min(1, sensitivity))
	// Multiplier of every threshold: 2 (strict) .. 0.5 (eager).
	k := math.Pow(2, 1-2*sensitivity)

	rep := &Report{Sensitivity: sensitivity}
	td, err := timeDomain(ctx, p, k, func(v float64) { progress(0.4 * v) })
	if err != nil {
		return nil, err
	}
	rep.Stats = td.stats
	if rep.Stats.LUFS, err = Loudness(ctx, p, 0, p.Duration()); err != nil {
		return nil, err
	}
	all := td.findings

	lt, err := longTerm(ctx, p, k)
	if err != nil {
		return nil, err
	}
	all = append(all, lt...)
	progress(0.6)

	vh, err := vehicles(ctx, p, k)
	if err != nil {
		return nil, err
	}
	all = append(all, vh...)
	progress(0.75)

	ev, err := events(ctx, p, k)
	if err != nil {
		return nil, err
	}
	all = append(all, dropExplained(ev, td.findings)...)
	progress(1)

	rep.Findings, rep.Omitted = limit(all)
	return rep, nil
}

// dropExplained removes brief spectral events caused by a click or a dropout
// that is already reported by a more specific detector.
func dropExplained(ev, known []Finding) []Finding {
	return slices.DeleteFunc(ev, func(e Finding) bool {
		if e.T1-e.T0 > 0.2 {
			return false
		}
		return slices.ContainsFunc(known, func(k Finding) bool {
			return (k.Kind == "click" || k.Kind == "dropout") && k.T0 < e.T1+0.03 && k.T1 > e.T0-0.03
		})
	})
}

func limit(all []Finding) ([]Finding, map[string]int) {
	slices.SortStableFunc(all, func(a, b Finding) int { return cmp.Compare(b.Severity, a.Severity) })
	count, omitted := map[string]int{}, map[string]int{}
	out := make([]Finding, 0, len(all))
	for _, f := range all {
		if count[f.Kind]++; count[f.Kind] > maxPerKind {
			omitted[f.Kind]++
			continue
		}
		f.Severity = math.Round(100*max(0, min(1, f.Severity))) / 100
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b Finding) int { return cmp.Compare(a.T0, b.T0) })
	for i := range out {
		out[i].ID = i + 1
	}
	return out, omitted
}

func amp(x float64) float64 { return 20 * math.Log10(max(x, 1e-10)) }
