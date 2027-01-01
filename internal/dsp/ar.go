package dsp

import "math"

// Burg fits an autoregressive model of the given order to several segments of
// one signal. The result a has a[0] = 1 and predicts x[n] = -sum a[k] x[n-k].
// Segments not longer than the order are ignored.
func Burg(segments [][]float64, order int) []float64 {
	a := make([]float64, 1, order+1)
	a[0] = 1
	var f, b [][]float64
	for _, s := range segments {
		if len(s) > order {
			f = append(f, append([]float64(nil), s...))
			b = append(b, append([]float64(nil), s...))
		}
	}
	for m := 1; m <= order; m++ {
		num, den := 0.0, 0.0
		for i := range f {
			for n := m; n < len(f[i]); n++ {
				num += f[i][n] * b[i][n-1]
				den += f[i][n]*f[i][n] + b[i][n-1]*b[i][n-1]
			}
		}
		if den < 1e-20 {
			break
		}
		k := -2 * num / den
		next := make([]float64, m+1, order+1)
		for i := range next {
			if i < m {
				next[i] += a[i]
			}
			if i > 0 {
				next[i] += k * a[m-i]
			}
		}
		a = next
		for i := range f {
			for n := len(f[i]) - 1; n >= m; n-- {
				fn, bn := f[i][n], b[i][n-1]
				f[i][n], b[i][n] = fn+k*bn, bn+k*fn
			}
		}
	}
	return a
}

// Interpolate replaces samples of x at the ascending indices missing, so that
// the prediction error of the model a is minimal. It returns false if the
// system can not be solved; x is then unchanged.
func Interpolate(x []float64, missing []int, a []float64) bool {
	p, m := len(a)-1, len(missing)
	if m == 0 {
		return true
	}
	// Autocorrelation of the model coefficients.
	c := make([]float64, p+1)
	for l := range c {
		for i := 0; i+l <= p; i++ {
			c[l] += a[i] * a[i+l]
		}
	}
	unknown := make([]bool, len(x))
	for _, i := range missing {
		unknown[i] = true
	}
	y := make([]float64, m)
	for r, i := range missing {
		for l := -p; l <= p; l++ {
			if j := i + l; j >= 0 && j < len(x) && !unknown[j] {
				y[r] -= c[max(l, -l)] * x[j]
			}
		}
	}
	// Banded Cholesky: entries are zero beyond a distance of p samples.
	low := make([][]float64, m) // low[r][d] is L[r][r-d]
	for r := range m {
		w := 0
		for w < r && missing[r]-missing[r-w-1] <= p {
			w++
		}
		row := make([]float64, w+1)
		for d := w; d >= 0; d-- {
			s := c[missing[r]-missing[r-d]]
			if d == 0 {
				s *= 1 + 1e-9
			}
			q := low[r-d]
			if d == 0 {
				q = row
			}
			for e := d + 1; e <= w && e-d < len(q); e++ {
				s -= row[e] * q[e-d]
			}
			if d > 0 {
				row[d] = s / q[0]
				continue
			}
			if s <= 0 || math.IsNaN(s) {
				return false
			}
			row[0] = math.Sqrt(s)
		}
		low[r] = row
	}
	for r := range y {
		for d := 1; d < len(low[r]); d++ {
			y[r] -= low[r][d] * y[r-d]
		}
		y[r] /= low[r][0]
	}
	for r := m - 1; r >= 0; r-- {
		y[r] /= low[r][0]
		for d := 1; d < len(low[r]); d++ {
			y[r-d] -= low[r][d] * y[r]
		}
	}
	for r, i := range missing {
		x[i] = y[r]
	}
	return true
}

// ExpInt is the exponential integral E1(x) for x > 0.
func ExpInt(x float64) float64 {
	if x < 1 {
		// Power series
		sum, term := -0.5772156649015329-math.Log(x), 1.0
		for k := 1.0; k < 30; k++ {
			term *= -x / k
			sum -= term / k
		}
		return sum
	}
	// Continued fraction, evaluated backwards
	t := 0.0
	for k := 60.0; k >= 1; k-- {
		t = k / (1 + k/(x+t))
	}
	return math.Exp(-x) / (x + t)
}
