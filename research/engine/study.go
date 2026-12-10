package main

import (
	"fmt"
	"math"
	"sort"
)

// market prints what simply holding did: Nifty 50 and the average stock, split into overnight and intraday.
func market(p *Panel, s *Set, from, to string) {
	a, b := p.day(from), p.day(to)
	var on, in []float64
	nifty := p.NC[min(b, len(p.Days))-1]/p.NC[max(a-1, 0)] - 1
	for t := max(a, 1); t < b && t < len(p.Days); t++ {
		var o, i, n float64
		for r := s.Start[t-1]; r < s.Start[t]; r++ {
			k := s.Sym[r]
			if isnan(p.O[k][t]) || isnan(p.C[k][t-1]) {
				continue
			}
			o += float64(p.O[k][t]/p.C[k][t-1] - 1)
			i += float64(p.C[k][t]/p.O[k][t] - 1)
			n++
		}
		if n > 0 {
			on, in = append(on, 100*o/n), append(in, 100*i/n)
		}
	}
	fmt.Printf("MARKET %s..%s: Nifty 50 %+.1f%% in total; average stock per day: overnight %+.3f%% (t %.1f), open to close %+.3f%% (t %.1f)\n",
		from, to, 100*nifty, mean(on), tNW(on, 5), mean(in), tNW(in, 5))
}

func rules(s *Set) []struct {
	n  string
	sc []float32
} {
	return []struct {
		n  string
		sc []float32
	}{
		{"random", s.random(3)}, {"momentum 12-1", s.feat("mom12_1", 1)}, {"reversal 5d", s.feat("ret5", -1)}, {"reversal 1d", s.feat("ret1", -1)},
		{"momentum 20d", s.feat("ret20", 1)}, {"low volatility", s.feat("vol60", -1)}, {"near 250d high", s.feat("hi250", 1)}, {"high delivery", s.feat("delivrel", 1)},
	}
}

// events: mean excess return (over the day's universe) after each kind of filing, t-statistic on daily averages.
func events(p *Panel, s *Set, spans [][2]string) {
	col := map[string][]uint8{}
	for i, n := range s.Names {
		col[n] = s.X[i]
	}
	type ev struct {
		n string
		f func(r int32) bool
	}
	var evs []ev
	for _, r := range flagRules {
		c := col["f_"+r.name]
		evs = append(evs, ev{r.name, func(r int32) bool { return c[r] == 1 }})
	}
	res, ret, rel, ord := col["f_results"], col["ret1"], col["turnrel1"], col["f_order"]
	evs = append(evs,
		ev{"results, day's top 10% reaction", func(r int32) bool { return res[r] == 1 && ret[r] >= 57 }},
		ev{"results, top 10% + high turnover", func(r int32) bool { return res[r] == 1 && ret[r] >= 57 && rel[r] >= 51 }},
		ev{"results, bottom 10% reaction", func(r int32) bool { return res[r] == 1 && ret[r] <= 6 }},
		ev{"order, top 20% reaction", func(r int32) bool { return ord[r] == 1 && ret[r] >= 51 }},
		ev{"order, middle reaction", func(r int32) bool { return ord[r] == 1 && ret[r] > 13 && ret[r] < 51 }},
		ev{"any filing, top 5% + high turnover", func(r int32) bool { return col["n_ann"][r] > 0 && ret[r] >= 61 && rel[r] >= 57 }},
		ev{"no filing, top 5% + high turnover", func(r int32) bool { return col["n_ann"][r] == 0 && ret[r] >= 61 && rel[r] >= 57 }},
	)
	fmt.Println("\nEVENTS: mean gross excess % over the universe (t, events) for", spans)
	for _, e := range evs {
		line := fmt.Sprintf("%-36s", e.n)
		for _, tg := range []string{"T1", "T5", "T20"} {
			y := s.Y[tg]
			for _, sp := range spans {
				var d []float64
				cnt := 0
				for t := p.day(sp[0]); t < min(p.day(sp[1]), len(p.Days)); t++ {
					m, n, a, k := 0.0, 0.0, 0.0, 0.0
					for r := s.Start[t]; r < s.Start[t+1]; r++ {
						if isnan(y[r]) {
							continue
						}
						m += float64(y[r])
						n++
						if e.f(r) {
							a += float64(y[r])
							k++
						}
					}
					if k > 0 && n > 50 {
						d = append(d, a/k-m/n)
						cnt += int(k)
					}
				}
				line += fmt.Sprintf(" | %s %+.2f (%+.1f, %d)", tg, mean(d), tNW(d, max(1, hold[tg])), cnt)
			}
		}
		fmt.Println(line)
	}
}

// ic is the mean daily rank correlation of score and return.
func ic(p *Panel, s *Set, sc []float32, target string, from, to int) (float64, float64) {
	y := s.Y[target]
	var d []float64
	for t := from; t < to; t++ {
		var a, b []float64
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			if !isnan(sc[r]) && !isnan(y[r]) {
				a, b = append(a, float64(sc[r])), append(b, float64(y[r]))
			}
		}
		if len(a) > 50 {
			d = append(d, pearson(ranks(a), ranks(b)))
		}
	}
	return mean(d), tNW(d, hold[target])
}

func ranks(x []float64) []float64 {
	ix := make([]int, len(x))
	for i := range ix {
		ix[i] = i
	}
	sort.Slice(ix, func(i, j int) bool { return x[ix[i]] < x[ix[j]] })
	r := make([]float64, len(x))
	for i := 0; i < len(ix); {
		j := i
		for j < len(ix) && x[ix[j]] == x[ix[i]] {
			j++
		}
		for k := i; k < j; k++ {
			r[ix[k]] = float64(i+j) / 2
		}
		i = j
	}
	return r
}

func valid(p *Panel, s *Set) {
	if p.Days[len(p.Days)-1] > "2024-12-31" {
		panic("test data loaded in validation")
	}
	market(p, s, "2020-06-01", "2024-01-01")
	market(p, s, "2024-01-01", "2025-01-01")
	a, b, c := p.day("2020-06-01"), p.day("2024-01-01"), len(p.Days)
	for _, tg := range []string{"T1", "T5", "T20"} {
		fmt.Println("\nRULES", tg, "K=20, turnover >= Rs 10 crore")
		for _, r := range rules(s) {
			fmt.Println(s.port(p, r.n+" 2020-23", tg, r.sc, 20, 1000, 1, a, b))
			fmt.Println(s.port(p, r.n+" 2024", tg, r.sc, 20, 1000, 1, b, c))
		}
	}
	events(p, s, [][2]string{{"2020-06-01", "2024-01-01"}, {"2024-01-01", "2025-01-01"}})
	n := 0
	for _, tg := range []string{"T1", "T5", "T20"} {
		for _, kind := range []string{"price", "all"} {
			for gi, g := range grid {
				sc, m := s.walk(p, tg, kind, b, c, g)
				i, t := ic(p, s, sc, tg, b, c)
				fmt.Printf("\nMODEL %s %s grid%d: rank correlation %.4f (t %.1f); top features %v\n", tg, kind, gi, i, t, s.top(m, kind))
				for _, K := range []int{10, 20, 50} {
					for _, mt := range []float64{200, 1000, 5000} {
						n++
						fmt.Println(s.port(p, fmt.Sprintf("  long K%d turnover>=%.0fcr", K, mt/100), tg, sc, K, mt, 1, b, c))
					}
				}
				if tg == "T1" {
					fmt.Println(s.port(p, "  short K20 turnover>=50cr", tg, sc, 20, 5000, -1, b, c))
				}
			}
		}
	}
	fmt.Println("model variants tried:", n)
}

func (s *Set) top(m *Model, kind string) []string {
	cols := s.cols(kind)
	ix := make([]int, len(cols))
	tot := 0.0
	for i := range ix {
		ix[i] = i
		tot += m.Gain[i]
	}
	sort.Slice(ix, func(i, j int) bool { return m.Gain[ix[i]] > m.Gain[ix[j]] })
	var out []string
	for _, i := range ix[:8] {
		out = append(out, fmt.Sprintf("%s %.0f%%", s.Names[cols[i]], math.Round(100*m.Gain[i]/tot)))
	}
	return out
}

// test opens 2025-2026 with the configurations frozen in PROTOCOL.md.
func test(p *Panel, s *Set) {
	a, b := p.day("2025-01-01"), len(p.Days)
	market(p, s, "2025-01-01", "2026-01-01")
	market(p, s, "2026-01-01", "2026-12-31")
	fmt.Println()
	for _, tg := range []string{"T1", "T5", "T20"} {
		for _, r := range rules(s) {
			fmt.Println(s.port(p, "RULE "+tg+" "+r.n, tg, r.sc, 20, 1000, 1, a, b))
		}
	}
	for _, f := range []struct {
		n, tg, kind string
		turn, dir   float64
	}{
		{"P1 5d long, price", "T5", "price", 1000, 1}, {"P2 5d long, price+filings", "T5", "all", 1000, 1}, {"P3 intraday short", "T1", "all", 5000, -1},
		{"P4 intraday long", "T1", "all", 1000, 1}, {"P5 20d long, price", "T20", "price", 1000, 1},
	} {
		for seed := int64(1); seed <= 3; seed++ {
			g := grid[1]
			g.Seed = seed
			sc, m := s.walk(p, f.tg, f.kind, a, b, g)
			r := s.port(p, fmt.Sprintf("%s seed%d", f.n, seed), f.tg, sc, 20, f.turn, f.dir, a, b)
			fmt.Println()
			fmt.Println(r)
			if seed > 1 {
				continue
			}
			i, t := ic(p, s, sc, f.tg, a, b)
			fmt.Printf("   rank correlation %.4f (t %.1f); top features %v\n", i, t, s.top(m, f.kind))
			fmt.Printf("   break-even cost %.2f%% per round trip\n", r.Gross)
			// money: 1/h of the capital goes into each day's cohort
			h := math.Max(1, float64(hold[f.tg]))
			eq, peak, dd := 0.0, 0.0, 0.0
			for _, v := range r.series {
				eq += v / h
				peak = math.Max(peak, eq)
				dd = math.Max(dd, peak-eq)
			}
			fmt.Printf("   simple sum of net returns on the capital %+.0f%% over %d days, largest fall %.0f%%\n", eq, r.Days, dd)
			q := map[string][]float64{}
			var ks []string
			for k, v := range r.exSeries {
				d := p.Days[r.at[k]]
				key := fmt.Sprintf("%sQ%d", d[2:4], (int(dayTime(d).Month())-1)/3+1)
				if q[key] == nil {
					ks = append(ks, key)
				}
				q[key] = append(q[key], v)
			}
			line := "   net minus universe by quarter:"
			for _, k := range ks {
				line += fmt.Sprintf(" %s %+.2f", k, mean(q[k]))
			}
			fmt.Println(line)
		}
	}
	events(p, s, [][2]string{{"2025-01-01", "2026-12-31"}})
}
