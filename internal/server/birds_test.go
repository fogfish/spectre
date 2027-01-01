package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/birds"
)

// fakeBirdNET answers as the model does, without listening.
func fakeBirdNET(t *testing.T, bin, answer string) {
	t.Helper()
	dir := filepath.Join(bin, "birdnet")
	if err := os.MkdirAll(filepath.Join(dir, "venv", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"ready": "", "venv/bin/python": "#!/bin/sh\ncat >/dev/null\n" + answer + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBirds(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil || runtime.GOOS == "windows" {
		t.Skip("needs ffmpeg and a shell")
	}
	ts, store := start(t)
	var tr Track
	_ = json.Unmarshal(call(t, "POST", ts.URL+"/api/tracks?name=a.wav", strings.NewReader(string(twoTones(4))), 202), &tr)
	url := ts.URL + "/api/tracks/" + tr.ID
	if tr = waitReady(t, url); tr.Status != Ready {
		t.Fatalf("%+v", tr)
	}
	report := func() (r analysis.Report, birdsFound int) {
		_ = json.Unmarshal(call(t, "GET", url+"/report", nil, 200), &r)
		for _, f := range r.Findings {
			if f.Kind == birds.Kind {
				birdsFound++
			}
		}
		return r, birdsFound
	}
	before, _ := report()
	search := func() { call(t, "POST", url+"/birds", strings.NewReader(`{"sensitivity":0.5}`), 202) }

	if b := call(t, "POST", url+"/birds", strings.NewReader(`{}`), 503); !strings.Contains(string(b), "setup birds") {
		t.Errorf("%s", b)
	}

	fakeBirdNET(t, store.BinDir(), `echo '{"done": 2, "hits": [[0, "Parus major", "Great Tit", 0.8]]}'`)
	search()
	if tr = waitReady(t, url); tr.Status != Ready || tr.Error != "" {
		t.Fatalf("%+v", tr)
	}
	if r, n := report(); n != 1 || r.Birds != 0.3 || len(r.Findings) != len(before.Findings)+1 {
		t.Errorf("%+v", r)
	}

	// Birds survive a scan for other features, and a search that fails.
	call(t, "POST", url+"/analyze", strings.NewReader(`{"sensitivity":0.5}`), 202)
	waitReady(t, url)
	if r, n := report(); n != 1 || r.Birds != 0.3 {
		t.Errorf("%+v", r)
	}
	fakeBirdNET(t, store.BinDir(), `echo "no such model" >&2; exit 3`)
	search()
	if tr = waitReady(t, url); tr.Status != Ready || !strings.Contains(tr.Error, "no such model") {
		t.Errorf("%+v", tr)
	}
	if _, n := report(); n != 1 {
		t.Error("the former birds are gone")
	}
	if bad, out := use(t, ts.URL, "find_birds", object{"id": tr.ID}); !bad || !strings.Contains(out[0].Text, "no such model") {
		t.Errorf("%+v", out)
	}

	fakeBirdNET(t, store.BinDir(), `echo '{"done": 2, "hits": []}'`)
	if bad, out := use(t, ts.URL, "find_birds", object{"id": tr.ID}); bad || !strings.Contains(out[0].Text, `"searchedForBirds":true`) {
		t.Errorf("%+v", out)
	}
	if _, n := report(); n != 0 {
		t.Error("former birds are kept after a new search")
	}
}
