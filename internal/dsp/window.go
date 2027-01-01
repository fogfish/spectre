package dsp

import "math"

// Windows enumerates supported window functions.
var Windows = []string{"hann", "hamming", "blackman-harris", "rect"}

// Window returns coefficients of the periodic window; unknown names yield Hann.
func Window(name string, n int) []float64 {
	c := []float64{0.5, 0.5}
	switch name {
	case "hamming":
		c = []float64{0.54, 0.46}
	case "blackman-harris":
		c = []float64{0.35875, 0.48829, 0.14128, 0.01168}
	case "rect":
		c = []float64{1}
	}
	w := make([]float64, n)
	for i := range w {
		sign := 1.0
		for k, a := range c {
			w[i] += sign * a * math.Cos(2*math.Pi*float64(k)*float64(i)/float64(n))
			sign = -sign
		}
	}
	return w
}
