package birds

import (
	"bufio"
	"math"
	"strings"
	"testing"

	"github.com/fogfish/spectre/internal/media"
)

func TestFindingsJoinWindows(t *testing.T) {
	done := 0
	hits, err := read(bufio.NewReader(strings.NewReader(`{"done": 8, "hits": [[0,"Parus major","Great Tit",0.5],[0,"Corvus cornix","Hooded Crow",0.4],[2,"Parus major","Great Tit",0.9]]}
{"done": 11, "hits": [[10,"Parus major","",0.35]]}
`)), func(n int) { done = n })
	if err != nil || done != 11 || len(hits) != 4 {
		t.Fatalf("%+v %d %v", hits, done, err)
	}
	f := findings(hits, media.Format{Rate: 22050, Channels: 1, Frames: 22050 * 31})
	if len(f) != 3 {
		t.Fatalf("%+v", f)
	}
	if f[0].Title != "Hooded Crow" || f[0].T0 != 0 || f[0].T1 != 3 || f[0].F1 != 11025 {
		t.Errorf("%+v", f[0])
	}
	// One silent window does not split a song; the strongest window counts.
	if f[1].Title != "Great Tit" || f[1].T1 != 9 || math.Abs(f[1].Severity-0.65) > 1e-9 || !strings.Contains(f[1].Detail, "2 of 3 windows") {
		t.Errorf("%+v", f[1])
	}
	// The end of the recording limits the last window; the species stands in for a missing name.
	if f[2].Title != "Parus major" || f[2].T0 != 30 || f[2].T1 != 31 {
		t.Errorf("%+v", f[2])
	}
}

func TestUnreadableAnswer(t *testing.T) {
	for _, s := range []string{`{"done": 1, "hits": [[0]]}`, `{"done": 1, "hi`, `oops`} {
		if _, err := read(bufio.NewReader(strings.NewReader(s)), func(int) {}); err == nil {
			t.Errorf("%s is accepted", s)
		}
	}
}

func TestLeastScore(t *testing.T) {
	for s, want := range map[float64]float64{0: 0.6, 0.5: 0.3, 1: 0.15} {
		if v := LeastScore(s); math.Abs(v-want) > 1e-9 {
			t.Errorf("%g: %g", s, v)
		}
	}
}
