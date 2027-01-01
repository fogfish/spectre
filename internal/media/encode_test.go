package media

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEncodeMP3Rates(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	for _, c := range []struct{ rate, channels, want int }{
		{8000, 1, 8000}, {44100, 2, 44100}, {48000, 1, 48000}, {88200, 2, 44100}, {96000, 2, 48000}, {192000, 1, 48000},
	} {
		out := filepath.Join(t.TempDir(), "a.mp3")
		err := EncodeMP3(context.Background(), c.rate, c.channels, out, func(w io.Writer) error {
			_, err := w.Write(make([]byte, 4*c.rate*c.channels))
			return err
		})
		if err != nil {
			t.Errorf("%d Hz: %v", c.rate, err)
			continue
		}
		if s, err := Probe(context.Background(), out); err != nil || s.Codec != "mp3" || s.Rate != c.want || s.Channels != c.channels {
			t.Errorf("%d Hz: %+v %v", c.rate, s, err)
		}
	}
	want := errors.New("no samples")
	if err := EncodeMP3(context.Background(), 44100, 2, filepath.Join(t.TempDir(), "a.mp3"), func(io.Writer) error { return want }); err == nil {
		t.Error("the error of the source is lost")
	}
}
