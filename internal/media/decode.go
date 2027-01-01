package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Limits applied to every imported track.
const (
	MaxRate     = 192000
	MaxDuration = 4 * time.Hour
)

// Source describes the audio before decoding.
type Source struct {
	Codec     string `json:"codec"`
	Container string `json:"container"`
	BitRate   int    `json:"bitRate"`
	Rate      int    `json:"rate"`
	Channels  int    `json:"channels"`
	Title     string `json:"title,omitempty"`
	Duration  float64
}

// Probe reads stream parameters with ffprobe.
func Probe(ctx context.Context, path string) (*Source, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe",
		"-select_streams", "a:0", "-show_entries",
		"stream=codec_name,sample_rate,channels,bit_rate:format=format_name,duration,bit_rate:format_tags=title",
		"-of", "json", "file:"+path)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("ffprobe is not installed (brew install ffmpeg)")
		}
		return nil, fmt.Errorf("not a readable media file: %s", lastLine(stderr.String()))
	}
	var v struct {
		Streams []struct {
			Codec   string `json:"codec_name"`
			Rate    string `json:"sample_rate"`
			Ch      int    `json:"channels"`
			BitRate string `json:"bit_rate"`
		}
		Format struct {
			Name     string            `json:"format_name"`
			Duration string            `json:"duration"`
			BitRate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		}
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, err
	}
	if len(v.Streams) == 0 {
		return nil, errors.New("the file has no audio stream")
	}
	s := &Source{Codec: v.Streams[0].Codec, Container: v.Format.Name, Channels: v.Streams[0].Ch}
	for k, t := range v.Format.Tags {
		if strings.EqualFold(k, "title") {
			s.Title = t
		}
	}
	s.Rate, _ = strconv.Atoi(v.Streams[0].Rate)
	s.Duration, _ = strconv.ParseFloat(v.Format.Duration, 64)
	if s.BitRate, _ = strconv.Atoi(v.Streams[0].BitRate); s.BitRate == 0 {
		s.BitRate, _ = strconv.Atoi(v.Format.BitRate)
	}
	if s.Rate <= 0 || s.Channels <= 0 {
		return nil, errors.New("the audio stream has unknown sample rate or channels")
	}
	return s, nil
}

// Decode converts the first audio stream into raw float32 at its native rate.
func Decode(ctx context.Context, src *Source, in, out string, progress func(float64)) (rate, channels int, err error) {
	if src.Duration > MaxDuration.Seconds() {
		return 0, 0, fmt.Errorf("audio is longer than the %v limit", MaxDuration)
	}
	rate, channels = min(src.Rate, MaxRate), min(src.Channels, 2)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-y",
		"-protocol_whitelist", "file,pipe", "-i", "file:"+in, "-map", "0:a:0", "-vn",
		"-t", strconv.Itoa(int(MaxDuration.Seconds())),
		"-ac", strconv.Itoa(channels), "-ar", strconv.Itoa(rate),
		"-progress", "pipe:1", "-f", "f32le", "file:"+out)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = runLines(cmd, func(line string) {
		if us, ok := strings.CutPrefix(line, "out_time_us="); ok && src.Duration > 0 {
			if v, err := strconv.ParseFloat(us, 64); err == nil {
				progress(min(1, v/1e6/src.Duration))
			}
		}
	})
	if err != nil {
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		return 0, 0, fmt.Errorf("decoding failed: %s", lastLine(stderr.String()))
	}
	return rate, channels, nil
}

func runLines(cmd *exec.Cmd, f func(string)) error {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		f(strings.TrimSpace(sc.Text()))
	}
	_, _ = io.Copy(io.Discard, stdout)
	return cmd.Wait()
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if s == "" {
		return "unknown error"
	}
	return s
}
