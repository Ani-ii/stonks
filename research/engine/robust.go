package main

import (
	"fmt"
	"math"
	"sort"
)

// remake computes another return for every row. f gets the stock and the decision day and returns % or NaN.
func (s *Set) remake(p *Panel, f func(k, t int) float32) []float32 {
	out := make([]float32, len(s.Sym))
	for t := range p.Days {
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			out[r] = f(int(s.Sym[r]), t)
		}
	}
	return out
}

// robust stress-tests the frozen P1 and P3. Written after P1's test result was seen, before P3's; it can only
// weaken a result, never select one.
func robust(p *Panel, s *Set) {
	T := len(p.Days)
	a := p.day("2025-01-01")
	pct := func(x, y float32) float32 { return (y/x - 1) * 100 }
	with := func(tg string, y []float32, f func()) {
		old := s.Y[tg]
		s.Y[tg] = y
		f()
		s.Y[tg] = old
	}
	gap := func(k, t int) float64 { return float64(p.O[k][t+1]/p.C[k][t] - 1) }

	// ---- P1
	sc, _ := s.walk(p, "T5", "price", a, T, grid[1])
	base := s.port(p, "P1 as frozen", "T5", sc, 20, 1000, 1, a, T)
	fmt.Println(base)
	old := s.Y["T5"]
	vw := s.remake(p, func(k, t int) float32 {
		if t+6 >= T || isnan(p.VW[k][t+1]) || isnan(p.VW[k][t+6]) || p.H[k][t+1] == p.L[k][t+1] {
			return nan
		}
		return pct(p.VW[k][t+1], p.VW[k][t+6])
	})
	with("T5", vw, func() {
		fmt.Println(s.port(p, "P1 at average price of day, both ways", "T5", sc, 20, 1000, 1, a, T))
	})
	cl := s.remake(p, func(k, t int) float32 {
		if t+6 >= T || isnan(p.C[k][t+1]) || isnan(p.C[k][t+6]) || p.H[k][t+1] == p.L[k][t+1] {
			return nan
		}
		return pct(p.C[k][t+1], p.C[k][t+6])
	})
	with("T5", cl, func() { fmt.Println(s.port(p, "P1 at closing prices, a session later", "T5", sc, 20, 1000, 1, a, T)) })
	ng := append([]float32{}, old...)
	for t := 0; t < T-1; t++ {
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			if g := gap(int(s.Sym[r]), t); !(g < 0.04) {
				ng[r] = nan
			}
		}
	}
	with("T5", ng, func() { fmt.Println(s.port(p, "P1 skipping opens 4%+ up", "T5", sc, 20, 1000, 1, a, T)) })
	for _, c := range []float64{0.35, 0.6, 0.8, 1.0} {
		k := cost["T5"]
		cost["T5"] = c
		r := s.port(p, fmt.Sprintf("P1 cost %.2f%%", c), "T5", sc, 20, 1000, 1, a, T)
		fmt.Printf("%-44s net %+.3f (t %+.1f) vs-universe %+.3f (t %+.1f)\n", r.Name, r.Net, r.TNet, r.Excess, r.TExNet)
		cost["T5"] = k
	}
	// risk: regress on the universe return; compare with Nifty; concentration
	var x, yv, nf []float64
	for i, v := range base.series {
		u := v - base.exSeries[i]
		x, yv = append(x, u), append(yv, v)
		t := base.at[i]
		nf = append(nf, v-100*(p.NO[t+6]/p.NO[t+1]-1))
	}
	mx, my, cv, vv := mean(x), mean(yv), 0.0, 0.0
	for i := range x {
		cv += (x[i] - mx) * (yv[i] - my)
		vv += (x[i] - mx) * (x[i] - mx)
	}
	b := cv / vv
	al := make([]float64, len(x))
	for i := range x {
		al[i] = yv[i] - b*x[i]
	}
	fmt.Printf("P1 beta to the universe %.2f; alpha after beta %+.3f per 5 days (t %+.1f); net minus Nifty 50 %+.3f (t %+.1f)\n", b, mean(al), tNW(al, 5), mean(nf), tNW(nf, 5))
	for o := 0; o < 5; o++ {
		var d, e []float64
		for i := o; i < len(base.series); i += 5 {
			d, e = append(d, base.series[i]), append(e, base.exSeries[i])
		}
		fmt.Printf("  non-overlapping, start day %d: net %+.3f (t %+.1f) vs-universe %+.3f (t %+.1f) n=%d\n", o, mean(d), tNW(d, 0), mean(e), tNW(e, 0), len(d))
	}
	sorted := append([]float64{}, base.exSeries...)
	sort.Float64s(sorted)
	cut := len(sorted) / 50
	fmt.Printf("  vs-universe without the best 2%% of days %+.3f; without best and worst 2%% %+.3f\n", mean(sorted[:len(sorted)-cut]), mean(sorted[cut:len(sorted)-cut]))

	// earlier years, never looked at with a model before
	a0, b0 := p.day("2021-07-01"), p.day("2024-01-01")
	s0, _ := s.walk(p, "T5", "price", a0, b0, grid[1])
	fmt.Println(s.port(p, "P1 same settings, Jul 2021 - Dec 2023", "T5", s0, 20, 1000, 1, a0, b0))

	// ---- P3
	s3, _ := s.walk(p, "T1", "all", a, T, grid[1])
	fmt.Println(s.port(p, "P3 as frozen", "T1", s3, 20, 5000, -1, a, T))
	with("T1", s.remake(p, func(k, t int) float32 {
		if t+1 >= T || isnan(p.VW[k][t+1]) || p.H[k][t+1] == p.L[k][t+1] {
			return nan
		}
		return pct(p.VW[k][t+1], p.C[k][t+1])
	}), func() { fmt.Println(s.port(p, "P3 sold at the day's average price", "T1", s3, 20, 5000, -1, a, T)) })
	oldT1 := s.Y["T1"]
	for _, stop := range []float64{0.02, 0.04} {
		with("T1", s.remake(p, func(k, t int) float32 {
			if t+1 >= T || isnan(p.O[k][t+1]) || p.H[k][t+1] == p.L[k][t+1] {
				return nan
			}
			if g := gap(k, t); g <= -stop || g >= stop {
				return nan
			}
			return pct(p.O[k][t+1], p.C[k][t+1])
		}), func() {
			fmt.Println(s.port(p, fmt.Sprintf("P3 skipping opens %.0f%%+ up or down", 100*stop), "T1", s3, 20, 5000, -1, a, T))
		})
	}
	// a short that hits the upper limit cannot be covered that day
	lock, n := 0, 0
	for t := a; t < T-1; t++ {
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			k := s.Sym[r]
			if s.TurnMed[r] >= 5000 && !isnan(oldT1[r]) {
				n++
				up := float64(p.C[k][t+1]/p.C[k][t] - 1)
				if p.C[k][t+1] == p.H[k][t+1] && (math.Abs(up-0.05) < 0.002 || math.Abs(up-0.1) < 0.002 || math.Abs(up-0.2) < 0.002) {
					lock++
				}
			}
		}
	}
	fmt.Printf("stocks of Rs 50 crore+ ending at their upper limit: %.2f%% of stock-days\n", 100*float64(lock)/float64(n))
	for _, c := range []float64{0.2, 0.4, 0.5} {
		k := cost["T1"]
		cost["T1"] = c
		r := s.port(p, fmt.Sprintf("P3 cost %.2f%%", c), "T1", s3, 20, 5000, -1, a, T)
		fmt.Printf("%-44s net %+.3f (t %+.1f) vs-universe %+.3f (t %+.1f)\n", r.Name, r.Net, r.TNet, r.Excess, r.TExNet)
		cost["T1"] = k
	}
	s30, _ := s.walk(p, "T1", "all", a0, b0, grid[1])
	fmt.Println(s.port(p, "P3 same settings, Jul 2021 - Dec 2023", "T1", s30, 20, 5000, -1, a0, b0))
}
