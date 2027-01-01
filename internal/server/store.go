// Package server exposes tracks and their analysis over HTTP.
package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/birds"
	"github.com/fogfish/spectre/internal/media"
	"github.com/fogfish/spectre/internal/restore"
)

// Track states.
const (
	Downloading = "downloading"
	Decoding    = "decoding"
	Processing  = "processing"
	Analyzing   = "analyzing"
	Listening   = "listening" // for birds
	Ready       = "ready"
	Failed      = "failed"
)

// Marker is a user annotation; T1 > T0 makes it a region.
type Marker struct {
	T0    float64 `json:"t0"`
	T1    float64 `json:"t1"`
	F0    float64 `json:"f0"`
	F1    float64 `json:"f1"`
	Label string  `json:"label"`
}

// Track is one imported recording.
type Track struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Origin   string        `json:"origin"` // "file" or a YouTube URL
	Created  time.Time     `json:"created"`
	Status   string        `json:"status"`
	Progress float64       `json:"progress"`
	Error    string        `json:"error,omitempty"`
	Source   *media.Source `json:"source,omitempty"`
	Markers  []Marker      `json:"markers"`
	media.Format
	Duration float64 `json:"duration"`
	// Parent is the recording this version was made of, History all edits
	// since the import.
	Parent  string         `json:"parent,omitempty"`
	History []restore.Step `json:"history,omitempty"`
	// Digests of the source file and of the decoded samples.
	SHA256      string `json:"sha256,omitempty"`
	AudioSHA256 string `json:"audioSha256,omitempty"`
}

// playable tells that samples are decoded, although analysis may be running.
func (t Track) playable() bool { return t.Frames > 0 }

var errNotFound = errors.New("no such track")

// Store keeps tracks on disk: <dir>/tracks/<id>/{meta.json,audio.f32,report.json}.
type Store struct {
	dir    string
	ctx    context.Context
	jobs   chan struct{}
	wg     sync.WaitGroup
	mu     sync.Mutex
	tracks map[string]*Track
	cancel map[string]context.CancelFunc
}

var trackID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// NewStore opens the store; ctx bounds the life of background jobs.
func NewStore(ctx context.Context, dir string) (*Store, error) {
	s := &Store{dir: dir, ctx: ctx, jobs: make(chan struct{}, 2),
		tracks: map[string]*Track{}, cancel: map[string]context.CancelFunc{}}
	if err := os.MkdirAll(filepath.Join(dir, "tracks"), 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "tracks"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !trackID.MatchString(e.Name()) {
			continue
		}
		t := &Track{}
		b, err := os.ReadFile(s.path(e.Name(), "meta.json"))
		if err == nil {
			err = json.Unmarshal(b, t)
		}
		if err != nil || t.ID != e.Name() {
			slog.Warn("skip unreadable track", "id", e.Name(), "err", err)
			continue
		}
		s.tracks[t.ID] = t
		if t.Status != Ready && t.Status != Failed {
			if t.playable() {
				s.Reanalyze(t.ID, 0.5)
			} else {
				t.Status, t.Error = Failed, "interrupted by restart, please repeat it"
			}
		}
	}
	return s, nil
}

func (s *Store) path(id, name string) string { return filepath.Join(s.dir, "tracks", id, name) }

// BinDir is where helper programs are installed.
func (s *Store) BinDir() string { return filepath.Join(s.dir, "bin") }

// Wait blocks until background jobs finish.
func (s *Store) Wait() { s.wg.Wait() }

// List returns tracks, the newest first.
func (s *Store) List() []Track {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Track, 0, len(s.tracks))
	for _, t := range s.tracks {
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b Track) int {
		return cmp.Or(b.Created.Compare(a.Created), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Get returns a copy of the track.
func (s *Store) Get(id string) (Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tracks[id]; ok {
		return *t, nil
	}
	return Track{}, errNotFound
}

// update mutates the track; it is persisted if save is set.
func (s *Store) update(id string, save bool, f func(*Track)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tracks[id]
	if !ok {
		return errNotFound
	}
	f(t)
	if !save {
		return nil
	}
	return writeJSON(s.path(id, "meta.json"), t)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// Create allocates a track and its directory.
func (s *Store) Create(name, origin, status string) (Track, error) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	t := &Track{ID: hex.EncodeToString(b), Name: name, Origin: origin, Status: status,
		Created: time.Now().UTC(), Markers: []Marker{}}
	if err := os.MkdirAll(s.path(t.ID, ""), 0o755); err != nil {
		return Track{}, err
	}
	if err := writeJSON(s.path(t.ID, "meta.json"), t); err != nil {
		return Track{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tracks[t.ID] = t
	return *t, nil
}

// Delete cancels running work and removes the track.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tracks[id]; !ok {
		return errNotFound
	}
	if c := s.cancel[id]; c != nil {
		c()
	}
	delete(s.tracks, id)
	return os.RemoveAll(s.path(id, ""))
}

// run starts a job of the track. Only one job per track is allowed.
func (s *Store) run(id, status string, job func(ctx context.Context) error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tracks[id]
	if !ok || s.cancel[id] != nil {
		return false
	}
	// Visible at once, although the job may have to wait in the queue.
	t.Status, t.Progress, t.Error = status, 0, ""
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancel[id] = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		var err error
		select {
		case s.jobs <- struct{}{}:
			err = job(ctx)
			<-s.jobs
		case <-ctx.Done():
			err = ctx.Err()
		}
		s.mu.Lock()
		delete(s.cancel, id)
		s.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			slog.Error("job failed", "track", id, "err", err)
			_ = s.update(id, true, func(t *Track) { t.Status, t.Error = Failed, err.Error() })
		}
	}()
	return true
}

func (s *Store) progress(id string) func(float64) {
	return func(v float64) { _ = s.update(id, false, func(t *Track) { t.Progress = v }) }
}

func (s *Store) stage(id, status string) error {
	return s.update(id, true, func(t *Track) { t.Status, t.Progress, t.Error = status, 0, "" })
}

// Import decodes and analyses the media file; the file is consumed.
func (s *Store) Import(id, file string) {
	s.run(id, Decoding, func(ctx context.Context) error { return s.ingest(ctx, id, file, "") })
}

// ImportYouTube downloads the video audio, then decodes and analyses it.
func (s *Store) ImportYouTube(id, video string) {
	s.run(id, Downloading, func(ctx context.Context) error {
		bin := media.YTDLP(s.BinDir())
		if bin == "" {
			return media.ErrNoYTDLP
		}
		file, title, err := media.Download(ctx, bin, video, s.path(id, ""), s.progress(id))
		if err != nil {
			return err
		}
		return s.ingest(ctx, id, file, title)
	})
}

func (s *Store) ingest(ctx context.Context, id, file, title string) error {
	defer os.Remove(file)
	if err := s.stage(id, Decoding); err != nil {
		return err
	}
	src, err := media.Probe(ctx, file)
	if err != nil {
		return err
	}
	source, err := media.SHA256(file)
	if err != nil {
		return err
	}
	rate, ch, err := media.Decode(ctx, src, file, s.path(id, "audio.f32"), s.progress(id))
	if err != nil {
		return err
	}
	p, err := media.OpenPCM(s.path(id, "audio.f32"), rate, ch)
	if err != nil {
		return err
	}
	defer p.Close()
	if p.Frames == 0 {
		return errors.New("the audio stream is empty")
	}
	audio, err := media.SHA256(s.path(id, "audio.f32"))
	if err != nil {
		return err
	}
	err = s.update(id, true, func(t *Track) {
		t.SHA256, t.AudioSHA256 = source, audio
		t.Source, t.Format, t.Duration = src, p.Format, p.Duration()
		if title != "" {
			t.Name = title
		}
	})
	if err != nil {
		return err
	}
	return s.analyze(ctx, id, p, 0.5)
}

func (s *Store) analyze(ctx context.Context, id string, p *media.PCM, sensitivity float64) error {
	if err := s.stage(id, Analyzing); err != nil {
		return err
	}
	rep, err := analysis.Analyze(ctx, p, sensitivity, s.progress(id))
	if err != nil {
		return fmt.Errorf("analysis failed: %w", err)
	}
	// The sound is the same, so birds found earlier remain.
	if old, err := s.readReport(id); err == nil && old.Birds > 0 {
		rep.Birds = old.Birds
		rep.Replace(birds.Kind, slices.DeleteFunc(old.Findings, func(f analysis.Finding) bool { return f.Kind != birds.Kind }))
		if n := old.Omitted[birds.Kind]; n > 0 {
			rep.Omitted[birds.Kind] = n
		}
	}
	if err := writeJSON(s.path(id, "report.json"), rep); err != nil {
		return err
	}
	return s.stage(id, Ready)
}

// FindBirds searches for birds and adds them to the report. It returns false
// if the track is busy.
func (s *Store) FindBirds(id string, m birds.Model, sensitivity float64) bool {
	return s.run(id, Listening, func(ctx context.Context) error {
		err := s.findBirds(ctx, id, m, birds.LeastScore(sensitivity))
		if err == nil || ctx.Err() != nil {
			return err
		}
		// The recording and its former findings are still good.
		slog.Error("search for birds failed", "track", id, "err", err)
		return s.update(id, true, func(t *Track) { t.Status, t.Error = Ready, "search for birds failed: "+err.Error() })
	})
}

func (s *Store) findBirds(ctx context.Context, id string, m birds.Model, least float64) error {
	t, err := s.Get(id)
	if err != nil {
		return err
	}
	rep, err := s.readReport(id)
	if err != nil {
		return err
	}
	if err := s.stage(id, Listening); err != nil {
		return err
	}
	list, err := m.Find(ctx, s.path(id, "audio.f32"), t.Format, least, s.progress(id))
	if err != nil {
		return err
	}
	rep.Birds = least
	rep.Replace(birds.Kind, list)
	if err := writeJSON(s.path(id, "report.json"), rep); err != nil {
		return err
	}
	return s.stage(id, Ready)
}

// Reanalyze repeats detection with another sensitivity. It returns false if
// the track is busy.
func (s *Store) Reanalyze(id string, sensitivity float64) bool {
	return s.run(id, Analyzing, func(ctx context.Context) error {
		p, err := s.Open(id)
		if err != nil {
			return err
		}
		defer p.Close()
		return s.analyze(ctx, id, p, sensitivity)
	})
}

// Open gives access to samples of the track.
func (s *Store) Open(id string) (*media.PCM, error) {
	t, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if !t.playable() {
		return nil, errNotFound
	}
	return media.OpenPCM(s.path(id, "audio.f32"), t.Rate, t.Channels)
}

// report returns the stored JSON of the latest analysis.
func (s *Store) report(id string) ([]byte, error) { return os.ReadFile(s.path(id, "report.json")) }
