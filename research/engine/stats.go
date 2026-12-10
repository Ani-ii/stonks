package main

import "math"

func mean(x []float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func std(x []float64) float64 {
	m, s := mean(x), 0.0
	for _, v := range x {
		s += (v - m) * (v - m)
	}
	return math.Sqrt(s / float64(len(x)-1))
}

// tNW is the Newey-West t-statistic of the mean with the given number of lags (overlapping holding periods).
func tNW(x []float64, lags int) float64 {
	n := len(x)
	if n < 3 {
		return math.NaN()
	}
	m := mean(x)
	v := 0.0
	for _, a := range x {
		v += (a - m) * (a - m)
	}
	for l := 1; l <= lags && l < n; l++ {
		c := 0.0
		for i := l; i < n; i++ {
			c += (x[i] - m) * (x[i-l] - m)
		}
		v += 2 * (1 - float64(l)/float64(lags+1)) * c
	}
	if v <= 0 {
		return math.NaN()
	}
	return m / math.Sqrt(v) * float64(n)
}

func pearson(a, b []float64) float64 {
	ma, mb := mean(a), mean(b)
	var ab, aa, bb float64
	for i := range a {
		ab += (a[i] - ma) * (b[i] - mb)
		aa += (a[i] - ma) * (a[i] - ma)
		bb += (b[i] - mb) * (b[i] - mb)
	}
	return ab / math.Sqrt(aa*bb)
}
