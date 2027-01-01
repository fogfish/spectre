package media

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func TestYouTubeID(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.youtube.com/watch?v=jNQXAC9IVRw&t=3s": "jNQXAC9IVRw",
		"youtu.be/jNQXAC9IVRw?si=x":                        "jNQXAC9IVRw",
		"https://m.youtube.com/shorts/jNQXAC9IVRw":         "jNQXAC9IVRw",
		"https://www.youtube.com/live/jNQXAC9IVRw":         "jNQXAC9IVRw",
		"https://evil.com/watch?v=jNQXAC9IVRw":             "",
		"https://youtube.com.evil.com/watch?v=jNQXAC9IVRw": "",
		"file:///etc/passwd":                               "",
		"https://youtu.be/--exec":                          "",
		"":                                                 "",
	} {
		if got, err := YouTubeID(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
}

func TestPCMAndWAV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.f32")
	var raw []byte
	for i := 0; i < 2000; i++ {
		raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(float32(i-1000)/900))
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := OpenPCM(path, 8000, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	x := make([]float32, 8)
	if err := p.NewReader().Interleaved(-2, x); err != nil {
		t.Fatal(err)
	}
	if x[3] != 0 || x[4] != float32(-1000)/900 {
		t.Errorf("negative offset: %v", x)
	}
	_ = p.NewReader().Interleaved(998, x)
	if x[3] != float32(999)/900 || x[4] != 0 {
		t.Errorf("tail: %v", x)
	}
	all, err := io.ReadAll(p.NewWAV())
	if err != nil || len(all) != 44+4000 {
		t.Fatalf("wav size %d, %v", len(all), err)
	}
	if v := int16(binary.LittleEndian.Uint16(all[44:])); v != -32768 {
		t.Errorf("clamp: %d", v)
	}
	// Exercises Read and Seek at arbitrary, unaligned positions.
	if err := iotest.TestReader(p.NewWAV(), all); err != nil {
		t.Error(err)
	}
	if !bytes.HasPrefix(all, []byte("RIFF")) {
		t.Error("no RIFF header")
	}
}
