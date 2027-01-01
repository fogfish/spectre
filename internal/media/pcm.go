// Package media acquires audio (files, YouTube) and gives random access to
// decoded samples.
package media

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
)

// Format describes decoded audio.
type Format struct {
	Rate     int   `json:"rate"`
	Channels int   `json:"channels"`
	Frames   int64 `json:"frames"`
}

// Duration in seconds.
func (f Format) Duration() float64 { return float64(f.Frames) / float64(f.Rate) }

// PCM is raw interleaved float32 little endian audio on disk. Reads are
// positional, therefore one PCM may be shared between goroutines.
type PCM struct {
	Format
	f     *os.File
	minus *PCM  // subtracted from the samples of f
	start int64 // position of the first frame in f
	whole int64 // frames in f if this is a slice
}

// OpenPCM opens decoded audio.
func OpenPCM(path string, rate, channels int) (*PCM, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &PCM{Format: Format{rate, channels, st.Size() / int64(4*channels)}, f: f}, nil
}

// Close releases the file.
func (p *PCM) Close() error {
	if p.minus != nil {
		return errors.Join(p.f.Close(), p.minus.Close())
	}
	return p.f.Close()
}

// Reader reads PCM reusing its buffer; one per goroutine.
type Reader struct {
	*PCM
	buf   []byte
	minus *Reader
	tmp   []float32
}

// NewReader creates a reader.
func (p *PCM) NewReader() *Reader {
	r := &Reader{PCM: p}
	if p.minus != nil {
		r.minus = p.minus.NewReader()
	}
	return r
}

// Interleaved reads len(dst)/Channels frames from the given position. Samples
// outside of the audio are zero.
func (r *Reader) Interleaved(start int64, dst []float32) error {
	clear(dst)
	ch := int64(r.Channels)
	n := int64(len(dst)) / ch
	start += r.start // the slice shows what surrounds it
	from, to := max(start, 0), min(start+n, r.size())
	if to <= from {
		return nil
	}
	size := int((to - from) * ch * 4)
	if cap(r.buf) < size {
		r.buf = make([]byte, size)
	}
	b := r.buf[:size]
	if _, err := r.f.ReadAt(b, from*ch*4); err != nil && err != io.EOF {
		return err
	}
	out := dst[(from-start)*ch:]
	for i := 0; i < size/4; i++ {
		v := math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
		if v != v || math.IsInf(float64(v), 0) {
			v = 0
		}
		out[i] = v
	}
	if r.minus == nil {
		return nil
	}
	if cap(r.tmp) < len(dst) {
		r.tmp = make([]float32, len(dst))
	}
	t := r.tmp[:len(dst)]
	if err := r.minus.Interleaved(start-r.start, t); err != nil {
		return err
	}
	for i, v := range t {
		dst[i] -= v
	}
	return nil
}

// Mix selects the channel signal analysed: "l", "r", "side" or mono mix.
func Mix(src []float32, channels int, mode string, dst []float32) {
	if channels == 1 {
		copy(dst, src)
		return
	}
	for i := range dst {
		l, r := src[2*i], src[2*i+1]
		switch mode {
		case "l":
			dst[i] = l
		case "r":
			dst[i] = r
		case "side":
			dst[i] = (l - r) / 2
		default:
			dst[i] = (l + r) / 2
		}
	}
}

// WAVHeader builds a canonical RIFF header; 32 bits mean float, others integer.
func WAVHeader(rate, channels, bits int, frames int64) []byte {
	block := channels * bits / 8
	size := uint32(frames * int64(block))
	b := make([]byte, 0, 44)
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, 36+size)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	format := uint16(1)
	if bits == 32 {
		format = 3
	}
	b = binary.LittleEndian.AppendUint16(b, format)
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*block))
	b = binary.LittleEndian.AppendUint16(b, uint16(block))
	b = binary.LittleEndian.AppendUint16(b, uint16(bits))
	b = append(b, "data"...)
	return binary.LittleEndian.AppendUint32(b, size)
}

// WAV is an io.ReadSeeker that presents PCM as a 16 bit WAV file, converting on
// the fly. It lets http.ServeContent answer byte range requests.
type WAV struct {
	r    *Reader
	head []byte
	size int64
	pos  int64
}

// NewWAV creates the view.
func (p *PCM) NewWAV() *WAV {
	return &WAV{r: p.NewReader(), head: WAVHeader(p.Rate, p.Channels, 16, p.Frames),
		size: 44 + p.Frames*int64(p.Channels)*2}
}

// Seek implements io.Seeker.
func (w *WAV) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += w.pos
	case io.SeekEnd:
		off += w.size
	}
	if off < 0 {
		return 0, os.ErrInvalid
	}
	w.pos = off
	return off, nil
}

// Read implements io.Reader.
func (w *WAV) Read(b []byte) (int, error) {
	if w.pos >= w.size {
		return 0, io.EOF
	}
	if w.pos < 44 {
		n := copy(b, w.head[w.pos:])
		w.pos += int64(n)
		return n, nil
	}
	block := int64(w.r.Channels * 2)
	off := w.pos - 44
	frame, skip := off/block, int(off%block)
	want := min(int64(len(b)), w.size-w.pos, 1<<18)
	frames := (int64(skip) + want + block - 1) / block
	x := make([]float32, frames*int64(w.r.Channels))
	if err := w.r.Interleaved(frame, x); err != nil {
		return 0, err
	}
	raw := make([]byte, 2*len(x))
	for i, v := range x {
		s := math.Round(float64(v) * 32768)
		binary.LittleEndian.PutUint16(raw[2*i:], uint16(int16(max(-32768, min(32767, s)))))
	}
	n := copy(b[:want], raw[skip:])
	w.pos += int64(n)
	return n, nil
}

// Minus returns the sample by sample difference p - q. It owns both inputs.
func (p *PCM) Minus(q *PCM) (*PCM, error) {
	if p.Format != q.Format {
		return nil, errors.New("recordings differ in length or format")
	}
	return &PCM{Format: p.Format, f: p.f, minus: q}, nil
}

// Slice returns the frames [from, to), which may exceed the recording: there is
// silence outside. The slice shares the file and must not be closed.
func (p *PCM) Slice(from, to int64) *PCM {
	s := *p
	s.start, s.Frames, s.whole = p.start+from, to-from, p.size()
	if p.minus != nil {
		s.minus = p.minus.Slice(from, to)
	}
	return &s
}

// size is the number of frames in the file.
func (p *PCM) size() int64 {
	if p.whole > 0 {
		return p.whole
	}
	return p.Frames
}

// Writer stores interleaved samples in the format read by PCM.
type Writer struct {
	f   *os.File
	w   *bufio.Writer
	buf []byte
}

// CreatePCM creates the file.
func CreatePCM(path string) (*Writer, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &Writer{f: f, w: bufio.NewWriterSize(f, 1<<20)}, nil
}

// Write appends samples.
func (w *Writer) Write(x []float32) error {
	w.buf = w.buf[:0]
	for _, v := range x {
		w.buf = binary.LittleEndian.AppendUint32(w.buf, math.Float32bits(v))
	}
	_, err := w.w.Write(w.buf)
	return err
}

// Close flushes the file.
func (w *Writer) Close() error { return errors.Join(w.w.Flush(), w.f.Close()) }

// SHA256 is the hexadecimal digest of a file.
func SHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
