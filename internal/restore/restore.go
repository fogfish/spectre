// Package restore extracts, amplifies and repairs sound. An edit recipe turns
// one recording into a new one of the same length.
package restore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"

	"github.com/fogfish/spectre/internal/media"
)

// Edit is one step of a recipe. Zero T1 and F1 mean the end of the recording
// and the Nyquist frequency.
type Edit struct {
	Op string `json:"op"`
	// Region, for gain, heal and denoise. Repairs use the time only.
	T0 float64 `json:"t0,omitempty"`
	T1 float64 `json:"t1,omitempty"`
	F0 float64 `json:"f0,omitempty"`
	F1 float64 `json:"f1,omitempty"`
	// Lasso replaces the region of gain and heal by a closed polygon of points
	// [time, frequency].
	Lasso [][2]float64 `json:"lasso,omitempty"`
	// Gain in dB inside of the region, or outside of it if Outside is set.
	Gain    float64 `json:"gain,omitempty"`
	Outside bool    `json:"outside,omitempty"`
	// Noise is a time range with nothing but noise; without it denoise tracks
	// the noise by itself.
	Noise []float64 `json:"noise,omitempty"`
	// Reduction limits denoise, dB. 18 by default.
	Reduction float64 `json:"reduction,omitempty"`
	// Strength 0..1 of denoise and dereverb, or sensitivity of defect detection.
	Strength *float64 `json:"strength,omitempty"`
	// Hz is the nominal mains frequency for dehum, 50 or 60.
	Hz float64 `json:"hz,omitempty"`
	// Target is the loudness wanted by level, dBFS RMS. -20 by default.
	Target float64 `json:"target,omitempty"`
}

// Step is an applied edit with its measured outcome.
type Step struct {
	Edit
	Result string `json:"result"`
}

func (e Edit) strength() float64 {
	if e.Strength == nil {
		return 0.5
	}
	return *e.Strength
}

// job is the environment of an operation. The edit is already normalised.
type job struct {
	ctx      context.Context
	in       *media.PCM
	out      interface{ Write([]float32) error }
	e        Edit
	progress func(float64)
}

var ops = map[string]func(*job) (string, error){
	"gain": gain, "heal": heal, "denoise": denoise, "dehum": dehum,
	"declick": declick, "declip": declip, "fill": fill, "level": level, "dereverb": dereverb,
}

// Ops lists names of the operations.
func Ops() []string {
	out := []string{}
	for k := range ops {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Normalise fills defaults and validates the edit for a recording.
func (e Edit) Normalise(f media.Format) (Edit, error) {
	dur, nyq := f.Duration(), float64(f.Rate)/2
	if len(e.Lasso) > 0 {
		if err := e.bounds(dur, nyq); err != nil {
			return e, err
		}
	}
	if e.T1 == 0 || (e.T1 > dur && e.T1 < dur+1) {
		e.T1 = dur
	}
	if e.F1 == 0 || e.F1 > nyq {
		e.F1 = nyq
	}
	fail := func(format string, a ...any) (Edit, error) {
		return e, fmt.Errorf(e.Op+": "+format, a...)
	}
	if ops[e.Op] == nil {
		return e, fmt.Errorf("unknown operation %q, use one of %v", e.Op, Ops())
	}
	for _, v := range append([]float64{e.T0, e.T1, e.F0, e.F1, e.Gain, e.Reduction, e.Hz, e.Target, e.strength()}, e.Noise...) {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fail("parameters must be finite")
		}
	}
	if e.T0 < 0 || e.T1 <= e.T0 || e.T1 > dur {
		return fail("time range %g..%g s is outside of the recording (%.3f s)", e.T0, e.T1, dur)
	}
	if e.F0 < 0 || e.F1 <= e.F0 {
		return fail("frequency range %g..%g Hz is invalid", e.F0, e.F1)
	}
	if s := e.strength(); s < 0 || s > 1 {
		return fail("strength must be 0..1")
	}
	switch e.Op {
	case "gain":
		if e.Gain == 0 || math.Abs(e.Gain) > 120 {
			return fail("gain must be -120..120 dB and not zero")
		}
	case "heal":
		if e.T0 == 0 && e.T1 == dur {
			return fail("select a region; there is nothing around the whole recording")
		}
	case "denoise":
		if e.Reduction == 0 {
			e.Reduction = 18
		}
		if e.Reduction < 1 || e.Reduction > 60 {
			return fail("reduction must be 1..60 dB")
		}
		if n := e.Noise; len(n) != 0 && (len(n) != 2 || n[0] < 0 || n[1] > dur+0.001 || n[1]-n[0] < 0.1) {
			return fail("noise must be a range [t0, t1] of at least 0.1 s")
		}
	case "dehum":
		if e.Hz != 0 && (e.Hz < 40 || e.Hz > 70) {
			return fail("hz must be 40..70, or absent to detect it")
		}
	case "level":
		if e.Target == 0 {
			e.Target = -20
		}
		if e.Target < -60 || e.Target > -6 {
			return fail("target must be -60..-6 dBFS")
		}
	}
	return e, nil
}

// Apply runs the recipe and writes the result to the file out.
func Apply(ctx context.Context, in *media.PCM, out string, edits []Edit, progress func(float64)) ([]Step, error) {
	if len(edits) == 0 {
		return nil, errors.New("the recipe is empty")
	}
	tmp := out + ".tmp"
	defer os.Remove(tmp)
	var steps []Step
	cur := in
	for i, e := range edits {
		e, err := e.Normalise(in.Format)
		if err != nil {
			return nil, err
		}
		w, err := media.CreatePCM(tmp)
		if err == nil {
			var res string
			res, err = ops[e.Op](&job{ctx, cur, w, e, func(v float64) {
				progress((float64(i) + v) / float64(len(edits)))
			}})
			err = errors.Join(err, w.Close())
			steps = append(steps, Step{e, res})
		}
		if cur != in {
			cur.Close()
		}
		if err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, out); err != nil {
			return nil, err
		}
		if cur, err = media.OpenPCM(out, in.Rate, in.Channels); err != nil {
			return nil, err
		}
		if cur.Frames != in.Frames {
			cur.Close()
			return nil, fmt.Errorf("%s: internal error, the length has changed", e.Op)
		}
	}
	return steps, cur.Close()
}

// stream copies audio block by block through f, which may change samples.
func (j *job) stream(f func(at int64, x []float32)) error {
	const block = 1 << 16
	rd, x := j.in.NewReader(), make([]float32, block*j.in.Channels)
	for at := int64(0); at < j.in.Frames; at += block {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		b := x[:min(block, j.in.Frames-at)*int64(j.in.Channels)]
		if err := rd.Interleaved(at, b); err != nil {
			return err
		}
		f(at, b)
		if err := j.out.Write(b); err != nil {
			return err
		}
		j.progress(float64(at) / float64(j.in.Frames))
	}
	return nil
}

func db(power float64) float64 { return 10 * math.Log10(max(power, 1e-20)) }
