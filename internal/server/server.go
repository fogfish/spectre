package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/birds"
	"github.com/fogfish/spectre/internal/dsp"
	"github.com/fogfish/spectre/internal/media"
)

const maxUpload = 4 << 30

type server struct {
	store  *Store
	remote bool
}

type httpError struct {
	code int
	msg  string
}

func (e httpError) Error() string { return e.msg }

func bad(format string, a ...any) error {
	return httpError{http.StatusBadRequest, fmt.Sprintf(format, a...)}
}

// New builds the HTTP handler. Unless remote is set only loopback host names
// are served, which defeats DNS rebinding.
func New(store *Store, static fs.FS, remote bool) http.Handler {
	s := &server{store, remote}
	mux := http.NewServeMux()
	handle := func(pattern string, f func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			err := f(w, r)
			if err == nil || r.Context().Err() != nil {
				return
			}
			code := http.StatusInternalServerError
			var he httpError
			switch {
			case errors.As(err, &he):
				code = he.code
			case errors.Is(err, errNotFound), errors.Is(err, os.ErrNotExist):
				code = http.StatusNotFound
			default:
				slog.Error("request failed", "path", r.URL.Path, "err", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		})
	}
	handle("GET /api/health", s.health)
	handle("GET /api/tracks", s.list)
	handle("POST /api/tracks", s.upload)
	handle("POST /api/youtube", s.youtube)
	handle("GET /api/tracks/{id}", s.get)
	handle("DELETE /api/tracks/{id}", s.remove)
	handle("PUT /api/tracks/{id}/markers", s.markers)
	handle("POST /api/tracks/{id}/analyze", s.analyze)
	handle("POST /api/tracks/{id}/birds", s.birds)
	handle("GET /api/tracks/{id}/report", s.report)
	handle("GET /api/tracks/{id}/audio.wav", s.audio)
	handle("GET /api/tracks/{id}/export.wav", s.export)
	handle("GET /api/tracks/{id}/export.mp3", s.export)
	handle("GET /api/tracks/{id}/spectrogram", s.spectrogram)
	handle("GET /api/tracks/{id}/waveform", s.waveform)
	handle("POST /api/tracks/{id}/process", s.process)
	handle("GET /api/tracks/{id}/spectrum", s.spectrum)
	handle("GET /api/tracks/{id}/similar", s.similar)
	handle("GET /api/tracks/{id}/authenticity", s.authenticity)
	handle("POST /api/tracks/{id}/extract", s.extract)
	handle("GET /api/tracks/{id}/mains", s.mains)
	handle("GET /api/tracks/{id}/music", s.music)
	handle("GET /api/tracks/{id}/compare", s.compare)
	handle("GET /api/tracks/{id}/image.png", s.image)
	handle("POST /mcp", s.mcp)
	handle("GET /mcp", s.mcpOther)
	files := http.FileServerFS(static)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	return guard(mux, remote)
}

func guard(next http.Handler, remote bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if !remote && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		// Other sites must not change state through the visitor's browser.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" {
				if u, err := url.Parse(o); err != nil || u.Host != r.Host {
					http.Error(w, "forbidden origin", http.StatusForbidden)
					return
				}
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	return json.NewEncoder(w).Encode(v)
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		return bad("malformed request: %v", err)
	}
	return nil
}

func (s *server) health(w http.ResponseWriter, _ *http.Request) error {
	has := func(name string) bool { _, err := exec.LookPath(name); return err == nil }
	_, listens := birds.Open(s.store.BinDir())
	return reply(w, http.StatusOK, map[string]bool{
		"birds":  listens,
		"ffmpeg": has("ffmpeg") && has("ffprobe"),
		"ytdlp":  media.YTDLP(s.store.BinDir()) != "",
	})
}

func (s *server) list(w http.ResponseWriter, _ *http.Request) error {
	return reply(w, http.StatusOK, s.store.List())
}

func (s *server) get(w http.ResponseWriter, r *http.Request) error {
	t, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, t)
}

// upload accepts the file as the raw request body.
func (s *server) upload(w http.ResponseWriter, r *http.Request) error {
	name := strings.TrimSpace(filepath.Base(r.URL.Query().Get("name")))
	if name == "" || name == "." {
		name = "untitled"
	}
	t, err := s.store.Create(name, "file", Decoding)
	if err != nil {
		return err
	}
	file := s.store.path(t.ID, "source.bin")
	if err := save(file, http.MaxBytesReader(w, r.Body, maxUpload)); err != nil {
		_ = s.store.Delete(t.ID)
		return bad("upload failed: %v", err)
	}
	s.store.Import(t.ID, file)
	return reply(w, http.StatusAccepted, t)
}

func save(path string, r io.Reader) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

func (s *server) youtube(w http.ResponseWriter, r *http.Request) error {
	var req struct{ URL string }
	if err := decode(w, r, &req); err != nil {
		return err
	}
	id, err := media.YouTubeID(req.URL)
	if err != nil {
		return bad("%v", err)
	}
	if media.YTDLP(s.store.BinDir()) == "" {
		return httpError{http.StatusServiceUnavailable, media.ErrNoYTDLP.Error()}
	}
	t, err := s.store.Create("YouTube "+id, "https://www.youtube.com/watch?v="+id, Downloading)
	if err != nil {
		return err
	}
	s.store.ImportYouTube(t.ID, id)
	return reply(w, http.StatusAccepted, t)
}

func (s *server) remove(w http.ResponseWriter, r *http.Request) error {
	if err := s.store.Delete(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) markers(w http.ResponseWriter, r *http.Request) error {
	m := []Marker{}
	if err := decode(w, r, &m); err != nil {
		return err
	}
	if m == nil {
		m = []Marker{}
	}
	if err := s.store.update(r.PathValue("id"), true, func(t *Track) { t.Markers = m }); err != nil {
		return err
	}
	return reply(w, http.StatusOK, m)
}

func (s *server) analyze(w http.ResponseWriter, r *http.Request) error {
	var req struct{ Sensitivity float64 }
	if err := decode(w, r, &req); err != nil {
		return err
	}
	t, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	if !t.playable() || !s.store.Reanalyze(t.ID, req.Sensitivity) {
		return httpError{http.StatusConflict, "the track is busy"}
	}
	return reply(w, http.StatusAccepted, struct{}{})
}

func (s *server) birds(w http.ResponseWriter, r *http.Request) error {
	var req struct{ Sensitivity float64 }
	if err := decode(w, r, &req); err != nil {
		return err
	}
	if err := s.listen(r.PathValue("id"), req.Sensitivity); err != nil {
		return err
	}
	return reply(w, http.StatusAccepted, struct{}{})
}

// listen starts the search for birds.
func (s *server) listen(id string, sensitivity float64) error {
	t, err := s.store.Get(id)
	if err != nil {
		return err
	}
	m, ok := birds.Open(s.store.BinDir())
	if !ok {
		return httpError{http.StatusServiceUnavailable, birds.ErrNotInstalled.Error()}
	}
	if t.Status != Ready || !s.store.FindBirds(id, m, sensitivity) {
		return errBusy
	}
	return nil
}

func (s *server) report(w http.ResponseWriter, r *http.Request) error {
	t, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	b, err := s.store.report(t.ID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, json.RawMessage(b))
}

func (s *server) audio(w http.ResponseWriter, r *http.Request) error {
	t, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	signal := r.URL.Query().Get("signal")
	p, err := s.store.OpenSignal(t.ID, signal)
	if err != nil {
		return err
	}
	defer p.Close()
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("ETag", `"`+t.ID+signal+`"`)
	http.ServeContent(w, r, "", t.Created, p.NewWAV())
	return nil
}

// number parses a finite query parameter.
func number(q url.Values, name string, def float64) (float64, error) {
	v := q.Get(name)
	if v == "" {
		return def, nil
	}
	x, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0, bad("parameter %s is not a number", name)
	}
	return x, nil
}

func view(q url.Values, dur float64) (v analysis.View, err error) {
	var cols, nfft float64
	for _, p := range []struct {
		to   *float64
		name string
		def  float64
	}{{&v.T0, "t0", 0}, {&v.T1, "t1", dur}, {&cols, "cols", 1000}, {&nfft, "nfft", 2048}} {
		if *p.to, err = number(q, p.name, p.def); err != nil {
			return v, err
		}
	}
	v.Cols, v.NFFT, v.Window, v.Channel = int(cols), int(nfft), q.Get("window"), q.Get("ch")
	switch {
	case v.T0 < 0 || v.T1 <= v.T0 || v.T1 > dur+1:
		return v, bad("invalid time range")
	case cols < 1 || cols > 4096:
		return v, bad("cols must be 1..4096")
	case nfft < 128 || nfft > 32768 || v.NFFT&(v.NFFT-1) != 0:
		return v, bad("nfft must be a power of two, 128..32768")
	}
	return v, nil
}

func (s *server) open(r *http.Request) (*media.PCM, analysis.View, error) {
	p, err := s.store.OpenSignal(r.PathValue("id"), r.URL.Query().Get("signal"))
	if err != nil {
		return nil, analysis.View{}, err
	}
	v, err := view(r.URL.Query(), p.Duration())
	if err != nil {
		p.Close()
		return nil, v, err
	}
	return p, v, nil
}

func (s *server) spectrogram(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	m, err := analysis.Spectrogram(r.Context(), p, v)
	if err != nil {
		return err
	}
	return sendBytes(w, m)
}

func (s *server) waveform(w http.ResponseWriter, r *http.Request) error {
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	x, err := analysis.Waveform(r.Context(), p, v)
	if err != nil {
		return err
	}
	// Supported platforms and browsers are little endian.
	return sendBytes(w, unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(x))), 4*len(x)))
}

func sendBytes(w http.ResponseWriter, b []byte) error {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "no-store")
	_, err := w.Write(b)
	return err
}

// passBands parses "lo-hi,lo-hi". An absent parameter means no filtering.
func passBands(q url.Values) ([]dsp.Range, bool, error) {
	if !q.Has("pass") {
		return nil, false, nil
	}
	var out []dsp.Range
	for _, x := range strings.Split(q.Get("pass"), ",") {
		if x == "" {
			continue
		}
		a, b, _ := strings.Cut(x, "-")
		lo, e1 := strconv.ParseFloat(a, 64)
		hi, e2 := strconv.ParseFloat(b, 64)
		if e1 != nil || e2 != nil || !(lo < hi) || (len(out) > 0 && lo < out[len(out)-1].Hi) {
			return nil, false, bad("pass must be ordered ranges lo-hi,lo-hi")
		}
		if len(out) == 256 {
			return nil, false, bad("too many pass bands")
		}
		out = append(out, dsp.Range{Lo: lo, Hi: hi})
	}
	return out, true, nil
}

// export sends the selected time range, optionally band filtered, as MP3 or as
// a WAV of 24 bit, or 32 bit float that keeps levels above full scale.
func (s *server) export(w http.ResponseWriter, r *http.Request) error {
	t, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	pass, filtered, err := passBands(r.URL.Query())
	if err != nil {
		return err
	}
	bits := 24
	switch r.URL.Query().Get("bits") {
	case "", "24":
	case "32":
		bits = 32
	default:
		return bad("bits must be 24 or 32")
	}
	p, v, err := s.open(r)
	if err != nil {
		return err
	}
	defer p.Close()
	from := int64(v.T0 * float64(p.Rate))
	to := min(int64(v.T1*float64(p.Rate)), p.Frames)
	if to <= from {
		return bad("the selection is empty")
	}
	name := strings.TrimSuffix(t.Name, filepath.Ext(t.Name))
	if t.Origin != "file" {
		name = t.Name
	}
	attach := func(ext string) {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + " (spectre)" + ext}))
	}
	if strings.HasSuffix(r.URL.Path, ".mp3") {
		return sendMP3(w, r, p.Rate, p.Channels, func() { attach(".mp3") }, func(out io.Writer) error {
			return writeSamples(r.Context(), out, p, from, to, pass, filtered, 32)
		})
	}
	attach(".wav")
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.FormatInt(44+(to-from)*int64(bits/8*p.Channels), 10))
	if _, err := w.Write(media.WAVHeader(p.Rate, p.Channels, bits, to-from)); err != nil {
		return err
	}
	return writeSamples(r.Context(), w, p, from, to, pass, filtered, bits)
}

// sendMP3 encodes the float samples written by feed. Nothing is sent, and head
// is not called, before the encoding succeeds.
func sendMP3(w http.ResponseWriter, r *http.Request, rate, channels int, head func(), feed func(io.Writer) error) error {
	f, err := os.CreateTemp("", "spectre-*.mp3")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := media.EncodeMP3(r.Context(), rate, channels, f.Name(), feed); err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	head()
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	_, err = io.Copy(w, f)
	return err
}

// writeSamples writes the frames [from, to), optionally band filtered.
func writeSamples(ctx context.Context, w io.Writer, p *media.PCM, from, to int64, pass []dsp.Range, filtered bool, bits int) error {
	h := []float64{1}
	if filtered {
		h = dsp.BandFilter(pass, p.Rate, dsp.Taps(p.Rate))
	}
	conv, rd := dsp.NewConvolver(h), p.NewReader()
	// The filter needs len(h)-1 samples of history; half of it is the delay
	// which is removed, so that the export is aligned with the original.
	skip := int64(len(h) - 1)
	at := from + skip/2 - skip
	raw := make([]float32, conv.Block*p.Channels)
	z := make([]complex128, conv.Block)
	out := make([]byte, 0, len(raw)*bits/8)
	left := to - from
	for left > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := rd.Interleaved(at, raw); err != nil {
			return err
		}
		at += int64(conv.Block)
		for i := range z {
			if p.Channels == 2 {
				z[i] = complex(float64(raw[2*i]), float64(raw[2*i+1]))
			} else {
				z[i] = complex(float64(raw[i]), 0)
			}
		}
		conv.Process(z)
		out = out[:0]
		for _, v := range z {
			if skip > 0 {
				skip--
				continue
			}
			if left == 0 {
				break
			}
			left--
			out = sample(out, real(v), bits)
			if p.Channels == 2 {
				out = sample(out, imag(v), bits)
			}
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return nil
}

func sample(b []byte, v float64, bits int) []byte {
	if bits == 32 {
		return binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(v)))
	}
	if bits == 16 {
		return binary.LittleEndian.AppendUint16(b, uint16(int16(max(-32768, min(32767, math.Round(v*32768))))))
	}
	x := int32(max(-1<<23, min(1<<23-1, math.Round(v*(1<<23)))))
	return append(b, byte(x), byte(x>>8), byte(x>>16))
}
