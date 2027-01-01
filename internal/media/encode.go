package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"time"
)

// EncodeMP3 stores audio as MP3 of 320 kbit/s. The function feed writes raw
// interleaved float32 little endian samples. The output is a file, not a
// stream, because the header with the exact length is written at the end.
func EncodeMP3(ctx context.Context, rate, channels int, out string, feed func(io.Writer) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{"-v", "error", "-y", "-protocol_whitelist", "file,pipe",
		"-f", "f32le", "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "-i", "pipe:0",
		"-c:a", "libmp3lame", "-b:a", "320k"}
	// MP3 ends at 48 kHz; keep the ratio of the rates simple.
	if rate > 48000 {
		to := 48000
		if rate%44100 == 0 {
			to = 44100
		}
		args = append(args, "-ar", strconv.Itoa(to))
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "-f", "mp3", "file:"+out)...)
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("ffmpeg is not installed (brew install ffmpeg)")
		}
		return err
	}
	fed := feed(in)
	in.Close()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// If ffmpeg stops, feed fails with a broken pipe: its own message is better.
	if err != nil {
		return fmt.Errorf("MP3 encoding failed: %s", lastLine(stderr.String()))
	}
	return fed
}
