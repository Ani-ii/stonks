package main

import (
	"math"
	"math/rand"
	"testing"
)

// The trainer must find a planted non-linear signal on unseen rows and find nothing in pure noise.
func TestGBDT(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const n, f = 40000, 10
	X := make([][]uint8, f)
	for k := range X {
		X[k] = make([]uint8, n)
		for i := range X[k] {
			X[k][i] = uint8(rng.Intn(64))
		}
	}
	y, z := make([]float32, n), make([]float32, n)
	for i := range y {
		s := 0.0
		if (X[0][i] > 40) != (X[1][i] > 20) {
			s = 1
		}
		y[i] = float32(s + 0.5*math.Sin(float64(X[2][i])/10) + rng.NormFloat64())
		z[i] = float32(rng.NormFloat64())
	}
	var tr []int32
	for i := int32(0); i < n/2; i++ {
		tr = append(tr, i)
	}
	p := Params{Trees: 150, Leaves: 15, MinLeaf: 100, LR: 0.1, FeatFrac: 0.8, RowFrac: 0.8, L2: 1, Seed: 1}
	corr := func(m *Model, y []float32) float64 {
		var a, b []float64
		for i := n / 2; i < n; i++ {
			a = append(a, float64(m.Predict(X, int32(i))))
			b = append(b, float64(y[i]))
		}
		return pearson(a, b)
	}
	if c := corr(Train(X, y, tr, p), y); c < 0.45 { // best possible is about 0.52
		t.Errorf("planted signal: out-of-sample correlation %.3f", c)
	}
	if c := corr(Train(X, z, tr, p), z); math.Abs(c) > 0.03 {
		t.Errorf("noise: correlation %.3f", c)
	}
}
