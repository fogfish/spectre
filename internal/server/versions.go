package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/forensic"
	"github.com/fogfish/spectre/internal/media"
	"github.com/fogfish/spectre/internal/music"
	"github.com/fogfish/spectre/internal/picture"
	"github.com/fogfish/spectre/internal/restore"
)

var errBusy = httpError{http.StatusConflict, "the track is busy"}

// Process renders a new version of the track.
func (s *Store) Process(id string, edits []restore.Edit) (Track, error) {
	parent, err := s.Get(id)
	if err != nil {
		return Track{}, err
	}
	if !parent.playable() {
		return Track{}, errBusy
	}
	if len(edits) == 0 || len(edits) > 50 {
		return Track{}, bad("a recipe has 1 to 50 edits")
	}
	for i, e := range edits {
		if edits[i], err = e.Normalise(parent.Format); err != nil {
			return Track{}, bad("%v", err)
		}
	}
	ops := []string{}
	for _, e := range edits {
		if len(ops) == 0 || ops[len(ops)-1] != e.Op {
			ops = append(ops, e.Op)
		}
	}
	t, err := s.Create(fmt.Sprintf("%s [%s]", parent.Name, strings.Join(ops, ", ")), parent.Origin, Processing)
	if err != nil {
		return Track{}, err
	}
	err = s.update(t.ID, true, func(v *Track) { v.Parent, v.SHA256, v.Source = parent.ID, parent.SHA256, parent.Source })
	if err != nil {
		return Track{}, err
	}
	s.run(t.ID, Processing, func(ctx context.Context) error {
		p, err := s.Open(parent.ID)
		if err != nil {
			return fmt.Errorf("the original recording: %w", err)
		}
		defer p.Close()
		out := s.path(t.ID, "audio.f32")
		steps, err := restore.Apply(ctx, p, out, edits, s.progress(t.ID))
		if err != nil {
			return err
		}
		sum, err := media.SHA256(out)
		if err != nil {
			return err
		}
		err = s.update(t.ID, true, func(v *Track) {
			v.Format, v.Duration, v.AudioSHA256 = p.Format, p.Duration(), sum
			v.History = append(append([]restore.Step{}, parent.History...), steps...)
		})
		if err != nil {
			return err
		}
		q, err := s.Open(t.ID)
		if err != nil {
			return err
		}
		defer q.Close()
		return s.analyze(ctx, t.ID, q, 0.5)
	})
	return s.Get(t.ID)
}

// OpenSignal opens the track itself (""), its parent ("before") or what
// processing has taken away ("removed").
func (s *Store) OpenSignal(id, signal string) (*media.PCM, error) {
	switch signal {
	case "":
		return s.Open(id)
	case "before", "removed":
	default:
		return nil, bad("signal must be before or removed")
	}
	t, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	before, err := s.Open(t.Parent)
	if errors.Is(err, errNotFound) {
		return nil, httpError{http.StatusNotFound, "the recording has no original, or it was deleted"}
	}
	if err != nil || signal == "before" {
		return before, err
	}
	after, err := s.Open(id)
	if err != nil {
		before.Close()
		return nil, err
	}
	d, err := before.Minus(after)
	if err != nil {
		before.Close()
		after.Close()
	}
	return d, err
}

func (s *server) process(w http.ResponseWriter, r *http.Request) error {
	var req struct{ Edits []restore.Edit }
	if err := decode(w, r, &req); err != nil {
		return err
	}
	t, err := s.store.Process(r.PathValue("id"), req.Edits)
	if err != nil {
		return err
	}
	return reply(w, http.StatusAccepted, t)
}

func (s *server) spectrum(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	a, err := analysis.Spectrum(r.Context(), p, v)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, a)
}

// band reads f0 and f1.
func band(q url.Values, lo float64, rate int) (f0, f1 float64, err error) {
	nyq := float64(rate) / 2
	if f0, err = number(q, "f0", lo); err != nil {
		return
	}
	if f1, err = number(q, "f1", nyq); err != nil {
		return
	}
	if f1 = min(f1, nyq); f0 < 0 || f1 <= f0 {
		err = bad("invalid frequency range")
	}
	return
}

func (s *server) similar(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	f0, f1, err := band(r.URL.Query(), 0, p.Rate)
	if err != nil {
		return err
	}
	least, err := number(r.URL.Query(), "score", 0.6)
	if err != nil {
		return err
	}
	m, err := similar(r.Context(), p, v, f0, f1, least)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, m)
}

func similar(ctx context.Context, p *media.PCM, v analysis.View, f0, f1, least float64) ([]analysis.Match, error) {
	if v.T1-v.T0 > 30 || v.T1-v.T0 < 0.005 {
		return nil, bad("select a sound of 5 ms to 30 s")
	}
	m, err := analysis.Similar(ctx, p, v, f0, f1, least)
	if err != nil && ctx.Err() == nil {
		err = bad("%v", err)
	}
	return m, err
}

func (s *server) mains(w http.ResponseWriter, r *http.Request) error {
	hz, err := number(r.URL.Query(), "hz", 0)
	if err != nil {
		return err
	}
	if hz != 0 && (hz < 40 || hz > 70) {
		return bad("hz must be 40..70, or absent to detect it")
	}
	p, err := s.store.Open(r.PathValue("id"))
	if err != nil {
		return err
	}
	defer p.Close()
	m, err := analysis.Mains(r.Context(), p, hz)
	if err != nil {
		return bad("%v", err)
	}
	return reply(w, http.StatusOK, m)
}

func (s *server) music(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	d, err := music.Describe(r.Context(), p, v.T0, min(v.T1, p.Duration()))
	if err != nil {
		return bad("%v", err)
	}
	return reply(w, http.StatusOK, d)
}

func (s *server) compare(w http.ResponseWriter, r *http.Request) error {
	c, err := s.comparison(r.Context(), r.PathValue("id"), r.URL.Query().Get("with"))
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, c)
}

func (s *server) comparison(ctx context.Context, a, b string) (*music.Comparison, error) {
	p, err := s.store.Open(a)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	q, err := s.store.Open(b)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	c, err := music.Compare(ctx, p, q)
	if err != nil {
		return nil, bad("%v", err)
	}
	return c, nil
}

// drawing reads picture options from a query.
func drawing(q url.Values, v analysis.View, rate int) (o picture.Options, err error) {
	o = picture.Options{Kind: q.Get("kind"), T0: v.T0, T1: v.T1, NFFT: v.NFFT, Channel: v.Channel,
		Relative: q.Get("relative") == "1" || q.Get("relative") == "true",
		Lines:    q.Get("lines") == "1" || q.Get("lines") == "true"}
	if o.Kind == "" {
		o.Kind = "spectrogram"
	}
	if o.F0, o.F1, err = band(q, 30, rate); err != nil {
		return
	}
	if o.F0 = max(o.F0, 10); o.F1 <= o.F0 {
		return o, bad("invalid frequency range")
	}
	lo, hi := -100.0, -10.0
	if o.Relative {
		lo, hi = 0, 40
	}
	if o.Lines {
		if o.Relative {
			return o, bad("choose relative or lines, not both")
		}
		lo, hi = 0, 15
	}
	if o.Floor, err = number(q, "floor", lo); err != nil {
		return
	}
	if o.Ceil, err = number(q, "ceil", hi); err != nil {
		return
	}
	if o.Ceil <= o.Floor {
		err = bad("ceil must be above floor")
	}
	return
}

func (s *server) image(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	o, err := drawing(r.URL.Query(), v, p.Rate)
	if err != nil {
		return err
	}
	img, err := picture.Draw(r.Context(), p, o)
	if err != nil {
		return bad("%v", err)
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	return png.Encode(w, img)
}

// readReport returns the stored report.
func (s *server) readReport(id string) (*analysis.Report, error) { return s.store.readReport(id) }

func (s *Store) readReport(id string) (*analysis.Report, error) {
	b, err := s.report(id)
	if err != nil {
		return nil, err
	}
	rep := &analysis.Report{}
	return rep, json.Unmarshal(b, rep)
}

func (s *server) authenticity(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.examine(r.Context(), r.PathValue("id"), r.URL.Query().Get("signal"))
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, rep)
}

func (s *server) examine(ctx context.Context, id, signal string) (*forensic.Report, error) {
	t, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	p, err := s.store.OpenSignal(id, signal)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	codec := ""
	if t.Source != nil {
		codec = t.Source.Codec
	}
	return forensic.Examine(ctx, p, codec)
}

// extract returns only the sound inside of a region as a WAV or MP3 file
// that starts at the beginning of the region.
func (s *server) extract(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		restore.Edit
		Signal string
		Bits   int
		Format string
	}
	if err := decode(w, r, &req); err != nil {
		return err
	}
	if req.Format != "" && req.Format != "wav" && req.Format != "mp3" {
		return bad("format must be wav or mp3")
	}
	if req.Bits == 0 {
		req.Bits = 16
	}
	if req.Bits != 16 && req.Bits != 24 && req.Bits != 32 {
		return bad("bits must be 16, 24 or 32")
	}
	p, err := s.store.OpenSignal(r.PathValue("id"), req.Signal)
	if err != nil {
		return err
	}
	defer p.Close()
	x, err := restore.Extract(r.Context(), p, req.Edit)
	if err != nil {
		return bad("%v", err)
	}
	if req.Format == "mp3" {
		return sendMP3(w, r, p.Rate, p.Channels, func() {}, func(out io.Writer) error {
			return binary.Write(out, binary.LittleEndian, x)
		})
	}
	out := media.WAVHeader(p.Rate, p.Channels, req.Bits, int64(len(x)/p.Channels))
	out = slices.Grow(out, len(x)*req.Bits/8)
	for _, v := range x {
		out = sample(out, float64(v), req.Bits)
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	_, err = w.Write(out)
	return err
}
