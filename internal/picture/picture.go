// Package picture draws labelled images of sound for programs that can look
// but not run the web interface.
package picture

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/fogfish/spectre/internal/analysis"
	"github.com/fogfish/spectre/internal/media"
	"github.com/fogfish/spectre/internal/music"
)

// Options select the content of a picture.
type Options struct {
	Kind     string // spectrogram, chroma or similarity
	T0, T1   float64
	F0, F1   float64
	NFFT     int
	Channel  string
	Relative bool    // levels above the median of each frequency
	Lines    bool    // levels above the median of the neighbouring frequencies
	Floor    float64 // dB
	Ceil     float64
}

const (
	width, height      = 1200, 600
	left, bottom, edge = 84, 34, 12
)

var (
	paper = color.RGBA{0x19, 0x19, 0x19, 255}
	ink   = color.RGBA{0xef, 0xef, 0xef, 255}
)

// Draw renders the picture.
func Draw(ctx context.Context, p *media.PCM, o Options) (image.Image, error) {
	if o.T1-o.T0 > music.MaxRange && o.Kind != "spectrogram" {
		return nil, fmt.Errorf("the range is longer than %d minutes, select a part", music.MaxRange/60)
	}
	switch o.Kind {
	case "spectrogram":
		return spectrogram(ctx, p, o)
	case "chroma":
		c, err := music.NewChromagram(ctx, p, o.T0, o.T1)
		if err != nil {
			return nil, err
		}
		cv := newCanvas(width, height)
		cv.fill(func(x, y float64) float64 {
			f := c.Frames[min(len(c.Frames)-1, int(x*float64(len(c.Frames))))]
			top := 1e-9
			for _, v := range f {
				top = max(top, v)
			}
			return f[min(11, int(y*12))] / top
		})
		for k, n := range music.Names {
			cv.yLabel((float64(k)+0.5)/12, n)
		}
		cv.timeAxis(o.T0, o.T1)
		return cv.img, nil
	case "similarity":
		m, err := music.Similarity(ctx, p, o.T0, o.T1)
		if err != nil {
			return nil, err
		}
		if len(m) < 2 {
			return nil, errors.New("the range is too short")
		}
		cv := newCanvas(700, 660)
		at := func(v float64) int { return min(len(m)-1, int(v*float64(len(m)))) }
		cv.fill(func(x, y float64) float64 { return (m[at(x)][at(y)] + 1) / 2 })
		cv.timeAxis(o.T0, o.T1)
		for _, t := range ticks(o.T0, o.T1, 8) {
			cv.yLabel((t-o.T0)/(o.T1-o.T0), clock(t))
		}
		return cv.img, nil
	}
	return nil, errors.New("kind must be spectrogram, chroma or similarity")
}

func spectrogram(ctx context.Context, p *media.PCM, o Options) (image.Image, error) {
	cv := newCanvas(width, height)
	v := analysis.View{T0: o.T0, T1: o.T1, Cols: cv.area.Dx(), NFFT: o.NFFT, Window: "hann", Channel: o.Channel}
	m, err := analysis.Spectrogram(ctx, p, v)
	if err != nil {
		return nil, err
	}
	bins, hz := o.NFFT/2+1, float64(p.Rate)/float64(o.NFFT)
	floor := make([]float64, bins)
	if o.Relative {
		whole := v
		whole.T0, whole.T1 = 0, p.Duration()
		a, err := analysis.Spectrum(ctx, p, whole)
		if err != nil {
			return nil, err
		}
		floor = a.Median
	}
	var lines []float32
	if o.Lines {
		if lines, err = analysis.Lines(ctx, m, p, v); err != nil {
			return nil, err
		}
	}
	perColumn := math.Max(1, (o.T1-o.T0)*float64(p.Rate)/float64(v.Cols*o.NFFT/2))
	rows := cv.area.Dy()
	lo, hi := math.Log2(o.F0), math.Log2(o.F1)
	freq := func(y float64) float64 { return math.Exp2(lo + y*(hi-lo)) }
	cv.fill(func(x, y float64) float64 {
		c := min(v.Cols-1, int(x*float64(v.Cols)))
		a, b := freq(y-0.5/float64(rows))/hz, freq(y+0.5/float64(rows))/hz
		level, n := -200.0, 1.0
		at := func(k int) float64 {
			if lines != nil {
				return float64(lines[c*bins+k])
			}
			return float64(m[c*bins+k])/analysis.QScale - analysis.QFloor - floor[k]
		}
		if b-a < 1.5 {
			mid := math.Min(float64(bins-1), (a+b)/2)
			k := min(bins-2, int(mid))
			level = at(k) + (at(k+1)-at(k))*(mid-float64(k))
		} else {
			for k := int(math.Ceil(a)); k <= min(bins-1, int(b)); k++ {
				level = math.Max(level, at(k))
			}
			n = b - a
		}
		if o.Relative {
			level -= analysis.PeakBias(perColumn * n)
		}
		if o.Lines {
			// The median holds the peaks of the frames already, not of the bins.
			level -= analysis.PeakBias(perColumn*n) - analysis.PeakBias(perColumn)
		}
		return (level - o.Floor) / (o.Ceil - o.Floor)
	})
	for f := 10.0; f < o.F1; f *= 10 {
		for _, k := range []float64{1, 2, 5} {
			if g := f * k; g >= o.F0 && g <= o.F1 {
				label := fmt.Sprintf("%gHz", g)
				if g >= 1000 {
					label = fmt.Sprintf("%gkHz", g/1000)
				}
				cv.yLabel((math.Log2(g)-lo)/(hi-lo), label)
			}
		}
	}
	cv.timeAxis(o.T0, o.T1)
	return cv.img, nil
}

type canvas struct {
	img  *image.RGBA
	area image.Rectangle
}

func newCanvas(w, h int) *canvas {
	c := &canvas{image.NewRGBA(image.Rect(0, 0, w, h)), image.Rect(left, edge, w-edge, h-bottom)}
	draw.Draw(c.img, c.img.Bounds(), image.NewUniform(paper), image.Point{}, draw.Src)
	return c
}

// fill colors the area by f(x, y) in 0..1, y upwards.
func (c *canvas) fill(f func(x, y float64) float64) {
	w, h := c.area.Dx(), c.area.Dy()
	for y := range h {
		for x := range w {
			v := f((float64(x)+0.5)/float64(w), 1-(float64(y)+0.5)/float64(h))
			c.img.SetRGBA(c.area.Min.X+x, c.area.Min.Y+y, magma(v))
		}
	}
}

func (c *canvas) rect(x, y, w, h int, col color.RGBA) {
	draw.Draw(c.img, image.Rect(x, y, x+w, y+h), image.NewUniform(col), image.Point{}, draw.Src)
}

func (c *canvas) yLabel(pos float64, s string) {
	y := c.area.Max.Y - 1 - int(pos*float64(c.area.Dy()-1))
	c.rect(left-6, y, 6, 1, ink)
	c.text(left-10-textWidth(s), max(0, min(c.img.Rect.Max.Y-14, y-7)), s)
}

func (c *canvas) timeAxis(t0, t1 float64) {
	for _, t := range ticks(t0, t1, 10) {
		x := c.area.Min.X + int((t-t0)/(t1-t0)*float64(c.area.Dx()-1))
		c.rect(x, c.area.Max.Y, 1, 6, ink)
		s := clock(t)
		c.text(min(c.img.Rect.Max.X-textWidth(s), x-textWidth(s)/2), c.area.Max.Y+10, s)
	}
}

func ticks(lo, hi float64, count int) []float64 {
	raw := (hi - lo) / float64(count)
	step := 7200.0
	for _, s := range []float64{0.001, 0.002, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600} {
		if s >= raw {
			step = s
			break
		}
	}
	out := []float64{}
	for i := math.Ceil(lo/step - 1e-9); i*step <= hi+1e-9; i++ {
		out = append(out, i*step)
	}
	return out
}

// clock prints seconds below a minute and m:ss above.
func clock(t float64) string {
	if t < 60 {
		return fmt.Sprintf("%gs", math.Round(t*1000)/1000)
	}
	s := math.Round(t*1000) / 1000
	m := math.Floor(s / 60)
	rest := s - 60*m
	if rest == math.Floor(rest) {
		return fmt.Sprintf("%.0f:%02.0f", m, rest)
	}
	return fmt.Sprintf("%.0f:%06.3f", m, rest)
}

var stops = [][3]float64{{0x00, 0x00, 0x04}, {0x18, 0x0f, 0x3d}, {0x44, 0x0f, 0x76}, {0x72, 0x1f, 0x81}, {0x9e, 0x2f, 0x7f},
	{0xcd, 0x40, 0x71}, {0xf1, 0x60, 0x5d}, {0xfd, 0x96, 0x68}, {0xfe, 0xca, 0x8d}, {0xfc, 0xfd, 0xbf}}

func magma(v float64) color.RGBA {
	p := math.Max(0, math.Min(1, v)) * float64(len(stops)-1)
	i := min(len(stops)-2, int(p))
	a, b, k := stops[i], stops[i+1], p-float64(i)
	mix := func(c int) uint8 { return uint8(a[c] + (b[c]-a[c])*k + 0.5) }
	return color.RGBA{mix(0), mix(1), mix(2), 255}
}

// glyphs of 5 by 7 pixels, one row per number; only what labels need.
var glyphs = map[rune][7]uint8{
	'0': {14, 17, 19, 21, 25, 17, 14}, '1': {4, 12, 4, 4, 4, 4, 14}, '2': {14, 17, 1, 2, 4, 8, 31},
	'3': {31, 2, 4, 2, 1, 17, 14}, '4': {2, 6, 10, 18, 31, 2, 2}, '5': {31, 16, 30, 1, 1, 17, 14},
	'6': {6, 8, 16, 30, 17, 17, 14}, '7': {31, 1, 2, 4, 8, 8, 8}, '8': {14, 17, 17, 14, 17, 17, 14},
	'9': {14, 17, 17, 15, 1, 2, 12}, '.': {0, 0, 0, 0, 0, 12, 12}, ':': {0, 12, 12, 0, 12, 12, 0},
	'#': {10, 10, 31, 10, 31, 10, 10}, 'k': {16, 16, 18, 20, 24, 20, 18}, 'H': {17, 17, 17, 31, 17, 17, 17},
	'z': {0, 0, 31, 2, 4, 8, 31}, 's': {0, 0, 15, 16, 14, 1, 30}, 'A': {14, 17, 17, 31, 17, 17, 17},
	'B': {30, 17, 17, 30, 17, 17, 30}, 'C': {14, 17, 16, 16, 16, 17, 14}, 'D': {28, 18, 17, 17, 17, 18, 28},
	'E': {31, 16, 16, 30, 16, 16, 31}, 'F': {31, 16, 16, 30, 16, 16, 16}, 'G': {14, 17, 16, 23, 17, 17, 15},
}

const zoom = 2

func textWidth(s string) int { return 6*zoom*len(s) - zoom }

func (c *canvas) text(x, y int, s string) {
	for _, r := range s {
		for row, bits := range glyphs[r] {
			for col := range 5 {
				if bits>>(4-col)&1 == 1 {
					c.rect(x+col*zoom, y+row*zoom, zoom, zoom, ink)
				}
			}
		}
		x += 6 * zoom
	}
}
