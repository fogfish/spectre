package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fogfish/spectre/internal/media"
)

func start(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store, err := NewStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(store, fstest.MapFS{"index.html": {Data: []byte("hi")}}, false))
	t.Cleanup(func() { ts.Close(); cancel(); store.Wait() })
	return ts, store
}

func call(t *testing.T, method, url string, body io.Reader, code int) []byte {
	t.Helper()
	req, _ := http.NewRequest(method, url, body)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != code {
		t.Fatalf("%s %s: %s %.200s", method, url, res.Status, b)
	}
	return b
}

// twoTones is a stereo WAV with 500 Hz and 5 kHz.
func twoTones(seconds int) []byte {
	const rate = 44100
	n := rate * seconds
	b := media.WAVHeader(rate, 2, 16, int64(n))
	for i := range n {
		s := 2 * math.Pi * float64(i) / rate
		v := uint16(int16(8000 * (math.Sin(500*s) + math.Sin(5000*s))))
		b = binary.LittleEndian.AppendUint16(b, v)
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	return b
}

func waitReady(t *testing.T, url string) Track {
	t.Helper()
	for range 200 {
		var tr Track
		if err := json.Unmarshal(call(t, "GET", url, nil, 200), &tr); err != nil {
			t.Fatal(err)
		}
		if tr.Status == Ready || tr.Status == Failed {
			return tr
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timeout")
	return Track{}
}

func level(wav []byte, f float64) float64 {
	re, im := 0.0, 0.0
	n := (len(wav) - 44) / 6
	for i := range n {
		b := wav[44+6*i:]
		v := float64(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24)) / (1 << 31)
		w := 1 - math.Cos(2*math.Pi*float64(i)/float64(n))
		re += w * v * math.Cos(2*math.Pi*f*float64(i)/44100)
		im += w * v * math.Sin(2*math.Pi*f*float64(i)/44100)
	}
	return 20 * math.Log10(2*math.Hypot(re, im)/float64(n)+1e-12)
}

// fromMP3 checks codec, bit rate and duration, and decodes to 24 bit WAV.
func fromMP3(t *testing.T, b []byte, seconds float64) []byte {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.mp3"), filepath.Join(dir, "a.raw")
	if err := os.WriteFile(in, b, 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := media.Probe(context.Background(), in)
	if err != nil || src.Codec != "mp3" || src.BitRate != 320000 {
		t.Fatalf("%+v %v", src, err)
	}
	if msg, err := exec.Command("ffmpeg", "-v", "error", "-i", in, "-ac", "2", "-ar", "44100", "-f", "s24le", out).CombinedOutput(); err != nil {
		t.Fatalf("%s", msg)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if d := float64(len(raw)) / 6 / 44100; math.Abs(d-seconds) > 0.001 {
		t.Errorf("MP3 lasts %f s, not %f", d, seconds)
	}
	return append(media.WAVHeader(44100, 2, 24, int64(len(raw)/6)), raw...)
}

func TestLifecycle(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ts, store := start(t)
	var tr Track
	if err := json.Unmarshal(call(t, "POST", ts.URL+"/api/tracks?name=a.wav", bytes.NewReader(twoTones(3)), 202), &tr); err != nil {
		t.Fatal(err)
	}
	u := ts.URL + "/api/tracks/" + tr.ID
	tr = waitReady(t, u)
	if tr.Status != Ready || tr.Rate != 44100 || tr.Channels != 2 || tr.Duration != 3 {
		t.Fatalf("%+v", tr)
	}

	if m := call(t, "GET", u+"/spectrogram?cols=10&nfft=1024", nil, 200); len(m) != 10*513 {
		t.Errorf("matrix size %d", len(m))
	}
	if m := call(t, "GET", u+"/waveform?cols=10", nil, 200); len(m) != 120 {
		t.Errorf("waveform size %d", len(m))
	}
	for _, q := range []string{"nfft=1000", "cols=0", "cols=99999", "t0=2&t1=1", "t0=NaN", "t1=1e9"} {
		call(t, "GET", u+"/spectrogram?"+q, nil, 400)
	}

	full := call(t, "GET", u+"/export.wav?t0=1&t1=2", nil, 200)
	cut := call(t, "GET", u+"/export.wav?t0=1&t1=2&pass=0-2000", nil, 200)
	if len(full) != 44+44100*6 || len(cut) != len(full) {
		t.Fatalf("export size %d %d", len(full), len(cut))
	}
	if a, b := level(full, 500), level(cut, 500); math.Abs(a-b) > 0.1 {
		t.Errorf("pass band changed %f -> %f", a, b)
	}
	if a, b := level(full, 5000), level(cut, 5000); a-b < 70 {
		t.Errorf("stop band leaks %f -> %f", a, b)
	}
	call(t, "GET", u+"/export.wav?pass=5-1", nil, 400)

	// MP3 of the whole recording, of a filtered range and of an area
	low := func(b []byte, seconds float64) {
		t.Helper()
		wav := fromMP3(t, b, seconds)
		if a, b := level(full, 500), level(wav, 500); math.Abs(a-b) > 0.5 {
			t.Errorf("MP3 changed the level %f -> %f", a, b)
		}
		if a, b := level(full, 5000), level(wav, 5000); a-b < 50 {
			t.Errorf("MP3 leaks %f -> %f", a, b)
		}
	}
	whole := fromMP3(t, call(t, "GET", u+"/export.mp3", nil, 200), 3)
	if a, b := level(full, 5000), level(whole, 5000); math.Abs(a-b) > 0.5 {
		t.Errorf("MP3 changed the level %f -> %f", a, b)
	}
	low(call(t, "GET", u+"/export.mp3?t0=1&t1=2&pass=0-2000", nil, 200), 1)
	low(call(t, "POST", u+"/extract", strings.NewReader(`{"t0":1,"t1":2,"f0":100,"f1":2000,"format":"mp3"}`), 200), 1)
	call(t, "GET", u+"/export.mp3?pass=5-1", nil, 400)
	call(t, "POST", u+"/extract", strings.NewReader(`{"t0":1,"t1":2,"f0":100,"f1":2000,"format":"ogg"}`), 400)

	call(t, "PUT", u+"/markers", strings.NewReader(`[{"t0":1,"t1":2,"label":"x"}]`), 200)
	call(t, "POST", u+"/analyze", strings.NewReader(`{"sensitivity":0.9}`), 202)
	waitReady(t, u)
	if b := call(t, "GET", u+"/report", nil, 200); !strings.Contains(string(b), `"sensitivity":0.9`) {
		t.Errorf("report %s", b)
	}

	again, err := NewStore(context.Background(), store.dir)
	if err != nil || len(again.List()) != 1 || again.List()[0].Markers[0].Label != "x" {
		t.Errorf("track is not persisted: %v", err)
	}

	call(t, "DELETE", u, nil, 204)
	call(t, "GET", u, nil, 404)
	call(t, "GET", u+"/audio.wav", nil, 404)
}

func TestGarbageUploadFails(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ts, _ := start(t)
	var tr Track
	_ = json.Unmarshal(call(t, "POST", ts.URL+"/api/tracks?name=../../x", strings.NewReader("garbage"), 202), &tr)
	if tr.Name != "x" {
		t.Errorf("name %q", tr.Name)
	}
	if tr = waitReady(t, ts.URL+"/api/tracks/"+tr.ID); tr.Status != Failed || tr.Error == "" {
		t.Errorf("%+v", tr)
	}
}

func TestGuard(t *testing.T) {
	ts, _ := start(t)
	for _, c := range []struct {
		method, host, origin string
		code                 int
	}{
		{"GET", "", "", 200},
		{"GET", "evil.com", "", 403},
		{"POST", "", "http://evil.com", 403},
	} {
		req, _ := http.NewRequest(c.method, ts.URL+"/api/tracks", strings.NewReader("x"))
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.code {
			t.Errorf("%+v: %s", c, res.Status)
		}
	}
	call(t, "POST", ts.URL+"/api/youtube", strings.NewReader(`{"url":"http://evil.com/watch?v=jNQXAC9IVRw"}`), 400)
}
