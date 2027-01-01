package server

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fogfish/spectre/internal/analysis"
)

func rpc(t *testing.T, base, method string, params any) json.RawMessage {
	t.Helper()
	b, _ := json.Marshal(object{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	var res struct {
		ID     int
		Result json.RawMessage
		Error  json.RawMessage
	}
	if err := json.Unmarshal(call(t, "POST", base+"/mcp", bytes.NewReader(b), 200), &res); err != nil || res.ID != 7 {
		t.Fatalf("%s: %+v %v", method, res, err)
	}
	if res.Error != nil {
		return res.Error
	}
	return res.Result
}

func use(t *testing.T, base, name string, args object) (isError bool, out []content) {
	t.Helper()
	var r struct {
		IsError bool
		Content []content
	}
	if err := json.Unmarshal(rpc(t, base, "tools/call", object{"name": name, "arguments": args}), &r); err != nil || len(r.Content) == 0 {
		t.Fatalf("%s: %+v %v", name, r, err)
	}
	return r.IsError, r.Content
}

func TestAgentLoop(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ts, _ := start(t)
	if r := rpc(t, ts.URL, "initialize", object{"protocolVersion": "2025-06-18"}); !strings.Contains(string(r), `"2025-06-18"`) {
		t.Errorf("%s", r)
	}
	if r := rpc(t, ts.URL, "initialize", object{"protocolVersion": "1999-01-01"}); !strings.Contains(string(r), protocols[0]) {
		t.Errorf("%s", r)
	}
	call(t, "POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), 202)
	call(t, "GET", ts.URL+"/mcp", nil, 405)
	if r := rpc(t, ts.URL, "nope", nil); !strings.Contains(string(r), "-32601") {
		t.Errorf("%s", r)
	}
	var list struct{ Tools []struct{ Name string } }
	if _ = json.Unmarshal(rpc(t, ts.URL, "tools/list", nil), &list); len(list.Tools) != 13 {
		t.Errorf("%+v", list)
	}

	file := filepath.Join(t.TempDir(), "tones.wav")
	if err := os.WriteFile(file, twoTones(4), 0o644); err != nil {
		t.Fatal(err)
	}
	bad, out := use(t, ts.URL, "import_audio", object{"path": file})
	var d struct{ Recording Track }
	if err := json.Unmarshal([]byte(out[0].Text), &d); bad || err != nil || d.Recording.Status != Ready || len(d.Recording.SHA256) != 64 {
		t.Fatalf("%s", out[0].Text)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("the source file is gone")
	}
	id := d.Recording.ID

	// Remove the 5 kHz tone and check all three signals.
	bad, out = use(t, ts.URL, "process", object{"id": id, "edits": []object{{"op": "gain", "f0": 4000, "f1": 6000, "gain": -60}}})
	if err := json.Unmarshal([]byte(out[0].Text), &d); bad || err != nil || d.Recording.Parent != id || len(d.Recording.History) != 1 {
		t.Fatalf("%s", out[0].Text)
	}
	u := ts.URL + "/api/tracks/" + d.Recording.ID
	levels := func(q string) (low, high float64) {
		b := call(t, "GET", u+"/export.wav?t0=1&t1=3"+q, nil, 200)
		return level(b, 500), level(b, 5000)
	}
	full, _ := levels("&signal=before")
	if l, h := levels(""); math.Abs(l-full) > 0.1 || h > full-55 {
		t.Errorf("processed %f %f", l, h)
	}
	if l, h := levels("&signal=removed"); math.Abs(h-full) > 0.1 || l > full-55 {
		t.Errorf("removed %f %f", l, h)
	}
	// 32 bit float export
	b := call(t, "GET", u+"/export.wav?bits=32", nil, 200)
	if len(b) != 44+4*44100*8 || binary.LittleEndian.Uint16(b[20:]) != 3 || binary.LittleEndian.Uint16(b[34:]) != 32 {
		t.Errorf("float export has %d bytes", len(b))
	}

	// Only the sound inside of a region
	b = call(t, "POST", u+"/extract", strings.NewReader(`{"signal":"before","bits":24,"t0":1,"t1":3,"f0":4000,"f1":6000}`), 200)
	if l, h := level(b, 500), level(b, 5000); len(b) != 44+2*44100*6 || l > full-80 || math.Abs(h-full) > 0.1 {
		t.Errorf("extract %d bytes, %f %f", len(b), l, h)
	}
	call(t, "POST", u+"/extract", strings.NewReader(`{"lasso":[[1,100],[2,200],[3,100]]}`), 200)
	call(t, "POST", u+"/extract", strings.NewReader(`{"lasso":[[1,100]]}`), 400)

	for _, kind := range []string{"spectrogram", "chroma", "similarity"} {
		bad, out = use(t, ts.URL, "render_picture", object{"id": id, "kind": kind, "relative": kind == "spectrogram"})
		if bad || len(out) != 2 {
			t.Fatalf("%s: %+v", kind, out[0])
		}
		raw, _ := base64.StdEncoding.DecodeString(out[1].Data)
		if img, err := png.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() < 600 {
			t.Errorf("%s: %v", kind, err)
		}
	}
	if bad, out = use(t, ts.URL, "render_picture", object{"id": id, "lines": true}); bad || !strings.Contains(out[0].Text, "neighbouring") {
		t.Errorf("lines: %+v", out[0])
	}
	if bad, _ = use(t, ts.URL, "render_picture", object{"id": id, "lines": true, "relative": true}); !bad {
		t.Error("lines and relative together")
	}
	for name, a := range map[string]object{"list_recordings": {}, "describe": {"id": id}, "analyze_music": {"id": id}, "check_authenticity": {"id": id},
		"measure_spectrum": {"id": id}, "compare": {"id": id, "reference": d.Recording.ID}} {
		if bad, out := use(t, ts.URL, name, a); bad || !json.Valid([]byte(out[0].Text)) {
			t.Errorf("%s: %s", name, out[0].Text)
		}
	}
	for name, a := range map[string]object{"describe": {"id": "../.."}, "import_audio": {"path": "x.wav"},
		"process": {"id": id, "edits": []object{{"op": "gain"}}}, "render_picture": {"id": id, "typo": 1},
		"analyze_music": {"id": id, "t0": 9, "t1": 3}, "find_similar": {"id": id, "t0": 1, "t1": 2, "f0": 5, "f1": 1}} {
		if bad, out := use(t, ts.URL, name, a); !bad {
			t.Errorf("%s: %s", name, out[0].Text)
		}
	}

	// Without the original only the version itself is left.
	call(t, "DELETE", ts.URL+"/api/tracks/"+id, nil, 204)
	call(t, "GET", u+"/audio.wav", nil, 200)
	call(t, "GET", u+"/audio.wav?signal=before", nil, 404)
}

func TestAgentFindsFeatures(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ts, _ := start(t)
	file := filepath.Join(t.TempDir(), "tones.wav")
	if err := os.WriteFile(file, twoTones(4), 0o644); err != nil {
		t.Fatal(err)
	}
	type result struct {
		Recording    Track
		Sensitivity  float64
		FindingCount map[string]int
		Matched      int
		NextOffset   int
		Findings     []analysis.Finding
	}
	ask := func(name string, a object) (r result) {
		t.Helper()
		bad, out := use(t, ts.URL, name, a)
		if err := json.Unmarshal([]byte(out[0].Text), &r); bad || err != nil {
			t.Fatalf("%s: %s", name, out[0].Text)
		}
		return r
	}
	id := ask("import_audio", object{"path": file}).Recording.ID

	// The recording has steady tones at 500 Hz and 5 kHz.
	tones := ask("list_findings", object{"id": id, "kinds": []string{"tone"}, "order": "time"})
	if tones.Matched != 2 || len(tones.Findings) != 2 || tones.FindingCount["tone"] != 2 || tones.Sensitivity != 0.5 {
		t.Fatalf("%+v", tones)
	}
	high := ask("list_findings", object{"id": id, "kinds": []string{"tone"}, "f0": 4000, "f1": 6000, "t0": 1, "t1": 2})
	if high.Matched != 1 || high.Findings[0].F0 < 4900 || high.Findings[0].F1 > 5100 {
		t.Errorf("%+v", high)
	}
	page := ask("list_findings", object{"id": id, "kinds": []string{"tone"}, "limit": 1})
	rest := ask("list_findings", object{"id": id, "kinds": []string{"tone"}, "limit": 1, "offset": page.NextOffset})
	if page.NextOffset != 1 || rest.NextOffset != 0 || len(rest.Findings) != 1 || page.Findings[0].ID == rest.Findings[0].ID ||
		page.Findings[0].Severity < rest.Findings[0].Severity {
		t.Errorf("%+v %+v", page, rest)
	}
	if r := ask("list_findings", object{"id": id, "kinds": []string{"dropout"}}); r.Matched != 0 || r.Findings == nil {
		t.Errorf("%+v", r)
	}
	// Silence has a low severity.
	mute := object{"op": "gain", "t0": 1, "t1": 3, "gain": -60}
	quiet := ask("process", object{"id": id, "edits": []object{mute, mute}}).Recording.ID
	for least, n := range map[float64]int{0: 1, 0.5: 0} {
		if r := ask("list_findings", object{"id": quiet, "kinds": []string{"silence"}, "minSeverity": least}); r.Matched != n {
			t.Errorf("%f: %+v", least, r)
		}
	}

	// Zero is a valid sensitivity and not the default.
	for _, v := range []float64{0, 1} {
		if r := ask("scan_features", object{"id": id, "sensitivity": v}); r.Recording.Status != Ready || r.Sensitivity != v {
			t.Errorf("%+v", r)
		}
		if r := ask("list_findings", object{"id": id}); r.Sensitivity != v {
			t.Errorf("%+v", r)
		}
	}
	if r := ask("scan_features", object{"id": id}); r.Sensitivity != 0.5 {
		t.Errorf("%+v", r)
	}

	for _, a := range []object{{"id": "nope"}, {"id": id, "kinds": []string{"splice"}}, {"id": id, "t0": 3, "t1": 1},
		{"id": id, "f0": 3, "f1": 1}, {"id": id, "limit": 1000}, {"id": id, "offset": -1}, {"id": id, "order": "x"}} {
		if bad, out := use(t, ts.URL, "list_findings", a); !bad {
			t.Errorf("%v: %s", a, out[0].Text)
		}
	}
	for _, a := range []object{{"id": "nope"}, {"id": id, "sensitivity": 2}} {
		if bad, out := use(t, ts.URL, "scan_features", a); !bad {
			t.Errorf("%v: %s", a, out[0].Text)
		}
	}
}

func TestImportByPathIsLocalOnly(t *testing.T) {
	s := &server{remote: true}
	if _, err := s.mcpImport(t.Context(), args{Path: "/etc/hosts"}); err == nil {
		t.Error("accepted")
	}
}
