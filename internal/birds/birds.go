// Package birds names birds by their voices with the BirdNET model, which runs
// on this computer in a separate Python process.
package birds

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/media"
)

// Kind of the findings.
const Kind = "bird"

const (
	window = 3.0 // seconds heard at once by the model
	rate   = 32000
)

//go:embed listen.py
var script string

// ErrNotInstalled explains how to enable the search.
var ErrNotInstalled = errors.New("BirdNET is not installed: run `spectre setup birds` (or `make setup-birds`) and try again")

const release = "https://zenodo.org/records/24362980/files/"

// Files of BirdNET+ 3.0, pinned by their digests.
var files = []struct{ name, url, sum string }{
	{"model.onnx", release + "BirdNET+_V3.0_Global_12K_FP32.onnx", "1486452fd754cbddca267f1ef6f15bd244178f117fd1461a4fbc0b14a8dca223"},
	{"labels.csv", release + "BirdNET+_V3.0_Global_12K_Labels.csv", "88d976477fac81127ac8ac4c215c37749d0a6537944112ea606d321317cb7640"},
}

// Model is an installed BirdNET.
type Model struct{ dir string }

func (m Model) python() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(m.dir, "venv", "Scripts", "python.exe")
	}
	return filepath.Join(m.dir, "venv", "bin", "python")
}

// Open returns the copy made by Install, if it is complete.
func Open(binDir string) (Model, bool) {
	m := Model{filepath.Join(binDir, "birdnet")}
	_, err := os.Stat(filepath.Join(m.dir, "ready"))
	return m, err == nil
}

// Install creates a Python environment in binDir and downloads the model.
func Install(ctx context.Context, binDir string, say func(string)) error {
	m := Model{filepath.Join(binDir, "birdnet")}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	// Until everything is in place the search stays off.
	ready := filepath.Join(m.dir, "ready")
	if err := os.Remove(ready); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		if python, err = exec.LookPath("python"); err != nil {
			return errors.New("Python 3.11 or later is required")
		}
	}
	say("installing ONNX Runtime")
	for _, args := range [][]string{
		{python, "-m", "venv", "--clear", filepath.Join(m.dir, "venv")},
		{m.python(), "-I", "-m", "pip", "install", "--quiet", "--disable-pip-version-check", "--only-binary", ":all:", "onnxruntime>=1.20,<2"},
	} {
		if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w\n%s", filepath.Base(args[0]), err, bytes.TrimSpace(out))
		}
	}
	for _, f := range files {
		path := filepath.Join(m.dir, f.name)
		if sum, err := media.SHA256(path); err == nil && sum == f.sum {
			continue
		}
		say("downloading " + f.url)
		if err := media.Fetch(ctx, f.url, f.sum, path, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(ready, nil, 0o644)
}

// LeastScore is the threshold for a sensitivity of 0..1.
func LeastScore(sensitivity float64) float64 {
	return leastScore * math.Pow(2, 1-2*max(0, min(1, sensitivity)))
}

const leastScore = 0.3 // at default sensitivity

// Find names the birds in the decoded audio at path.
func (m Model) Find(ctx context.Context, path string, f media.Format, least float64, progress func(float64)) ([]analysis.Finding, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var convErr, listenErr bytes.Buffer
	conv := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "file,pipe",
		"-f", "f32le", "-ar", strconv.Itoa(f.Rate), "-ac", strconv.Itoa(f.Channels), "-i", "file:"+path,
		"-ac", "1", "-ar", strconv.Itoa(rate), "-f", "f32le", "pipe:1")
	conv.Stderr = &convErr
	listen := exec.CommandContext(ctx, m.python(), "-I", "-c", script,
		filepath.Join(m.dir, "model.onnx"), filepath.Join(m.dir, "labels.csv"), fmt.Sprint(least))
	listen.Stderr = &listenErr
	listen.WaitDelay = 5 * time.Second

	pipe, err := conv.StdoutPipe()
	if err != nil {
		return nil, err
	}
	listen.Stdin = pipe.(*os.File) // given to the process as is, without a copy
	out, err := listen.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := conv.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	if err := listen.Start(); err != nil {
		cancel()
		_ = conv.Wait()
		return nil, err
	}
	// Only the listener holds the pipe now, so ffmpeg stops when it does.
	_ = pipe.Close()

	hits, parseErr := read(bufio.NewReader(out), func(done int) { progress(min(1, float64(done)*window/f.Duration())) })
	if parseErr != nil {
		cancel()
	}
	err = listen.Wait()
	convWait := conv.Wait()
	switch {
	case parseErr != nil:
		return nil, parseErr
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, fmt.Errorf("BirdNET: %w: %s", err, lastLine(listenErr.String()))
	case convWait != nil:
		return nil, fmt.Errorf("ffmpeg: %w: %s", convWait, lastLine(convErr.String()))
	}
	return findings(hits, f), nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndexByte(s, '\n')+1:]
}

// hit is a species heard in one window.
type hit struct {
	at            int
	species, name string
	score         float64
}

func read(r *bufio.Reader, progress func(done int)) ([]hit, error) {
	var out []hit
	dec := json.NewDecoder(r)
	for dec.More() {
		var v struct {
			Done int
			Hits [][4]any
		}
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("BirdNET gave an unreadable answer: %w", err)
		}
		for _, h := range v.Hits {
			at, a := h[0].(float64)
			species, b := h[1].(string)
			name, c := h[2].(string)
			score, d := h[3].(float64)
			if !a || !b || !c || !d {
				return nil, errors.New("BirdNET gave an unreadable answer")
			}
			out = append(out, hit{int(at), species, name, score})
		}
		progress(v.Done)
	}
	return out, nil
}

// findings joins windows of the same species with at most one window between.
func findings(hits []hit, f media.Format) []analysis.Finding {
	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.species, b.species), cmp.Compare(a.at, b.at))
	})
	var out []analysis.Finding
	for i := 0; i < len(hits); {
		j, best := i+1, hits[i].score
		for ; j < len(hits) && hits[j].species == hits[i].species && hits[j].at-hits[j-1].at <= 2; j++ {
			best = max(best, hits[j].score)
		}
		first, last := hits[i], hits[j-1]
		t0, t1 := float64(first.at)*window, min(float64(last.at+1)*window, f.Duration())
		i, j = j, j-i
		if t0 >= t1 {
			continue
		}
		title := cmp.Or(first.name, first.species)
		where := "one window of 3 s"
		if n := last.at - first.at + 1; n > 1 {
			where = fmt.Sprintf("%d of %d windows of 3 s", j, n)
		}
		out = append(out, analysis.Finding{Kind: Kind, Title: title,
			Detail:   fmt.Sprintf("%s, BirdNET score up to %.2f in %s. The score is not a probability, and the model does not tell the frequency", first.species, best, where),
			Severity: 0.2 + best/2, T0: t0, T1: t1, F0: 0, F1: min(rate/2, float64(f.Rate)/2)})
	}
	return out
}
