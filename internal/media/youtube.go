package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// YouTubeID extracts the video id. Only YouTube hosts are accepted, so that the
// service can not be used to fetch arbitrary addresses.
func YouTubeID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	bad := errors.New("not a YouTube video URL")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", bad
	}
	id := ""
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch strings.ToLower(u.Hostname()) {
	case "youtu.be":
		id = seg[0]
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "www.youtube-nocookie.com":
		if seg[0] == "watch" {
			id = u.Query().Get("v")
		} else if len(seg) > 1 && (seg[0] == "shorts" || seg[0] == "embed" || seg[0] == "live" || seg[0] == "v") {
			id = seg[1]
		}
	}
	if !videoID.MatchString(id) {
		return "", bad
	}
	return id, nil
}

// YTDLP locates yt-dlp: $SPECTRE_YTDLP, the copy installed by `spectre setup`,
// then PATH. It returns an empty string if there is none.
func YTDLP(binDir string) string {
	for _, p := range []string{os.Getenv("SPECTRE_YTDLP"), filepath.Join(binDir, ytdlpName())} {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	p, _ := exec.LookPath("yt-dlp")
	return p
}

// ErrNoYTDLP explains how to enable YouTube import.
var ErrNoYTDLP = errors.New("yt-dlp is not installed: run `spectre setup` (or `make setup`) and try again")

// Download fetches the best audio stream of the video into dir.
func Download(ctx context.Context, bin, id, dir string, progress func(float64)) (path, title string, err error) {
	args := []string{"--ignore-config", "--no-playlist", "--no-part", "--newline",
		"--no-simulate", "--progress", "--max-filesize", "2G",
		"--match-filter", fmt.Sprintf("!is_live & duration<=%d", int(MaxDuration.Seconds())),
		"-f", "bestaudio/best",
		"--print", "before_dl:SPECTRE_TITLE %(title)j",
		"--progress-template", "download:SPECTRE_PROGRESS %(progress._percent_str)s",
		"-o", filepath.Join(strings.ReplaceAll(dir, "%", "%%"), "source.%(ext)s")}
	// YouTube extraction needs a JavaScript runtime; yt-dlp enables only deno.
	if _, err := exec.LookPath("deno"); err != nil {
		if node, err := exec.LookPath("node"); err == nil {
			args = append(args, "--js-runtimes", "node:"+node)
		}
	}
	cmd := exec.CommandContext(ctx, bin, append(args, "--", "https://www.youtube.com/watch?v="+id)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = runLines(cmd, func(line string) {
		if v, ok := strings.CutPrefix(line, "SPECTRE_TITLE "); ok {
			_ = json.Unmarshal([]byte(v), &title)
		} else if v, ok := strings.CutPrefix(line, "SPECTRE_PROGRESS "); ok {
			if p, err := strconv.ParseFloat(strings.Trim(v, " %"), 64); err == nil {
				progress(p / 100)
			}
		}
	})
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if err != nil {
		return "", "", fmt.Errorf("YouTube download failed: %s", lastLine(stderr.String()))
	}
	files, _ := filepath.Glob(filepath.Join(dir, "source.*"))
	if len(files) == 0 {
		return "", "", errors.New("nothing was downloaded: the video is live, too long or too large")
	}
	return files[0], title, nil
}
