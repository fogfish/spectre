package media

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const ytdlpRelease = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"

func ytdlpName() string {
	if runtime.GOOS == "windows" {
		return "yt-dlp.exe"
	}
	return "yt-dlp"
}

// InstallYTDLP downloads the latest official release into binDir and verifies
// its published SHA-256 checksum.
func InstallYTDLP(ctx context.Context, binDir string) (string, error) {
	asset := map[string]string{
		"darwin/arm64": "yt-dlp_macos", "darwin/amd64": "yt-dlp_macos",
		"linux/amd64": "yt-dlp_linux", "linux/arm64": "yt-dlp_linux_aarch64",
		"windows/amd64": "yt-dlp.exe",
	}[runtime.GOOS+"/"+runtime.GOARCH]
	if asset == "" {
		return "", errors.New("no prebuilt yt-dlp for this platform, install it manually")
	}
	sums, err := fetch(ctx, ytdlpRelease+"SHA2-256SUMS")
	if err != nil {
		return "", err
	}
	defer sums.Close()
	want := ""
	for sc := bufio.NewScanner(sums); sc.Scan(); {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[1] == asset {
			want = f[0]
		}
	}
	if want == "" {
		return "", errors.New("release has no checksum for " + asset)
	}
	body, err := fetch(ctx, ytdlpRelease+asset)
	if err != nil {
		return "", err
	}
	defer body.Close()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(binDir, "download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), body)
	if err = errors.Join(err, tmp.Chmod(0o755), tmp.Close()); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", fmt.Errorf("checksum mismatch: %s != %s", got, want)
	}
	path := filepath.Join(binDir, ytdlpName())
	return path, os.Rename(tmp.Name(), path)
}

func fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return res.Body, nil
}
