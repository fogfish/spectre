// Package media acquires audio (files, YouTube) and gives random access to
// decoded samples.
package media

import (
	"encoding/binary"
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
	f *os.File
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
	return &PCM{Format{rate, channels, st.Size() / int64(4*channels)}, f}, nil
}

// Close releases the file.
func (p *PCM) Close() error { return p.f.Close() }

// Reader reads PCM reusing its buffer; one per goroutine.
type Reader struct {
	*PCM
	buf []byte
}

// NewReader creates a reader.
func (p *PCM) NewReader() *Reader { return &Reader{PCM: p} }

// Interleaved reads len(dst)/Channels frames from the given position. Samples
// outside of the audio are zero.
func (r *Reader) Interleaved(start int64, dst []float32) error {
	clear(dst)
	ch := int64(r.Channels)
	n := int64(len(dst)) / ch
	from, to := max(start, 0), min(start+n, r.Frames)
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

// WAVHeader builds a canonical RIFF header for integer PCM.
func WAVHeader(rate, channels, bits int, frames int64) []byte {
	block := channels * bits / 8
	size := uint32(frames * int64(block))
	b := make([]byte, 0, 44)
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, 36+size)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1)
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
