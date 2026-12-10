package main

import (
	"math"
	"sort"
	"sync"
)

// Set is the learning table: one row per stock and day in the universe. X[f][row] is a bin 0..63 (0 = missing).
type Set struct {
	Names      []string
	X          [][]uint8
	Sym, Day   []int32
	Y          map[string][]float32 // raw forward return in %, NaN = could not be entered or not known yet
	Start      []int32              // first row of each day (len = days+1)
	MinTurnLak float64
	TurnMed    []float32 // median turnover, Rs lakh
}

var horizons = []struct {
	name string
	days int
}{{"T1", 0}, {"T5", 5}, {"T20", 20}}

func (p *Panel) Build(minTurnLakh float64) *Set {
	T := len(p.Days)
	var names []string
	add := func(n string) int { names = append(names, n); return len(names) - 1 }
	type row struct {
		sym, day int32
		x        []float32
		y        [3]float32
		turn     float32
	}
	// ranked features first, then raw ones
	ranked := []string{"ret1", "ret2", "ret5", "ret10", "ret20", "ret60", "ret120", "mom12_1", "overnight", "intraday", "vol20", "vol60", "volratio",
		"hi20", "lo20", "hi250", "lo250", "turn", "turnrel5", "turnrel1", "deliv", "delivrel", "tradesize_rel", "closepos", "vwapdev", "range", "price",
		"maxret20", "skew20", "illiq", "beta60", "idio5"}
	for _, n := range ranked {
		add(n)
	}
	nr := len(names)
	raws := []string{"mkt1", "mkt5", "mkt20", "mktvol", "breadth", "weekday", "month"}
	for _, n := range raws {
		add(n)
	}
	nraw := len(names)
	for _, r := range flagRules {
		add("f_" + r.name)
	}
	add("n_ann")
	add("days_since_results")
	add("results_in5")
	F := len(names)

	// market: equal-weight return of EQ stocks
	mkt, breadth := make([]float64, T), make([]float64, T)
	for t := 1; t < T; t++ {
		s, n, up := 0.0, 0.0, 0.0
		for i := range p.Syms {
			if p.EQ[i][t] && !isnan(p.C[i][t]) && !isnan(p.C[i][t-1]) && p.Turn[i][t] > float32(minTurnLakh)/2 {
				r := float64(p.C[i][t]/p.C[i][t-1] - 1)
				s += math.Max(-.2, math.Min(.2, r))
				n++
				if r > 0 {
					up++
				}
			}
		}
		if n > 0 {
			mkt[t], breadth[t] = s/n, up/n
		}
	}
	cum := make([]float64, T+1)
	for t := 0; t < T; t++ {
		cum[t+1] = cum[t] + mkt[t]
	}

	byDay := make([][]row, T)
	var mu sync.Mutex
	parallel(len(p.Syms), func(a, b int) {
		for s := a; s < b; s++ {
			var ix []int // days this stock traded
			for t := 0; t < T; t++ {
				if !isnan(p.C[s][t]) && p.C[s][t] > 0 {
					ix = append(ix, t)
				}
			}
			var local []row
			lastRes := -1000
			k0 := 0
			for k, t := range ix {
				for ; k0 <= t; k0++ {
					if p.Flags[s][k0]&3 != 0 && (p.Flags[s][k0]&1 != 0) {
						lastRes = k0
					}
				}
				if k < 60 || !p.EQ[s][t] || p.Raw[s][t] < 20 || t-ix[k-20] > 30 {
					continue
				}
				C := func(j int) float64 { return float64(p.C[s][ix[k-j]]) }
				tv := make([]float64, 20)
				for j := range tv {
					tv[j] = float64(p.Turn[s][ix[k-j]])
				}
				st := append([]float64(nil), tv...)
				sort.Float64s(st)
				med := (st[9] + st[10]) / 2
				if med < minTurnLakh {
					continue
				}
				x := make([]float32, F)
				for i := range x {
					x[i] = nan
				}
				i := 0
				put := func(v float64) { x[i] = float32(v); i++ }
				ret := func(n int) float64 {
					if k < n {
						return math.NaN()
					}
					return C(0)/C(n) - 1
				}
				put(ret(1))
				put(ret(2))
				put(ret(5))
				put(ret(10))
				put(ret(20))
				put(ret(60))
				put(ret(120))
				if k >= 250 {
					put(C(20)/C(250) - 1)
				} else {
					put(math.NaN())
				}
				O, H, L := float64(p.O[s][t]), float64(p.H[s][t]), float64(p.L[s][t])
				put(O/C(1) - 1)
				put(C(0)/O - 1)
				rs := make([]float64, 60)
				ms := make([]float64, 60)
				for j := range rs {
					rs[j] = C(j)/C(j+1) - 1
					if k-j-1 >= 0 {
						ms[j] = cum[ix[k-j]+1] - cum[ix[k-j-1]+1]
					}
					if j == 59 {
						break
					}
				}
				v20, v60 := std(rs[:20]), std(rs[:59])
				put(v20)
				put(v60)
				put(v20 / (v60 + 1e-6))
				ext := func(n int) (float64, float64) {
					hi, lo := 0.0, math.Inf(1)
					for j := 0; j < n && j <= k; j++ {
						hi = math.Max(hi, float64(p.H[s][ix[k-j]]))
						lo = math.Min(lo, float64(p.L[s][ix[k-j]]))
					}
					return C(0)/hi - 1, C(0)/lo - 1
				}
				a1, b1 := ext(20)
				put(a1)
				put(b1)
				a1, b1 = ext(250)
				put(a1)
				put(b1)
				put(med)
				put(mean(tv[:5]) / (mean(tv) + 1e-9))
				put(tv[0] / (mean(tv) + 1e-9))
				dv, ts := make([]float64, 20), make([]float64, 20)
				for j := range dv {
					dv[j] = float64(p.Deliv[s][ix[k-j]])
					ts[j] = tv[j] / (float64(p.Trades[s][ix[k-j]]) + 1)
				}
				put(dv[0])
				put(dv[0] - mean(dv))
				put(ts[0] / (mean(ts) + 1e-9))
				if H > L {
					put((C(0) - L) / (H - L))
				} else {
					put(math.NaN())
				}
				put(C(0)/float64(p.VW[s][t]) - 1)
				put(H/L - 1)
				put(float64(p.Raw[s][t]))
				mx, sk := -1.0, 0.0
				m20 := mean(rs[:20])
				ill := 0.0
				for j := 0; j < 20; j++ {
					mx = math.Max(mx, rs[j])
					sk += math.Pow((rs[j]-m20)/(v20+1e-9), 3)
					ill += math.Abs(rs[j]) / (tv[j] + 1)
				}
				put(mx)
				put(sk)
				put(ill)
				mm := mean(ms[:59])
				var cv, vv float64
				for j := 0; j < 59; j++ {
					cv += rs[j] * (ms[j] - mm)
					vv += (ms[j] - mm) * (ms[j] - mm)
				}
				beta := cv / (vv + 1e-9)
				put(beta)
				put(ret(5) - beta*(cum[t+1]-cum[max(0, ix[k-5]+1)]))
				// raw
				put(mkt[t])
				put(cum[t+1] - cum[max(0, t-4)])
				put(cum[t+1] - cum[max(0, t-19)])
				put(std(mkt[max(0, t-19) : t+1]))
				put(breadth[t])
				tm := dayTime(p.Days[t])
				put(float64(tm.Weekday()))
				put(float64(tm.Month()))
				for q := range flagRules {
					put(float64(p.Flags[s][t] >> q & 1))
				}
				put(float64(p.NAnn[s][t]))
				put(float64(min(t-lastRes, 120)))
				r5 := 0.0
				if t-lastRes < 5 {
					r5 = 1
				}
				put(r5)

				r := row{sym: int32(s), day: int32(t), x: x, turn: float32(med)}
				for h, hz := range horizons {
					r.y[h] = p.fwd(s, t, hz.days)
				}
				local = append(local, r)
			}
			mu.Lock()
			for _, r := range local {
				byDay[r.day] = append(byDay[r.day], r)
			}
			mu.Unlock()
		}
	})
	set := &Set{Names: names, Y: map[string][]float32{}, MinTurnLak: minTurnLakh, X: make([][]uint8, F)}
	n := 0
	set.Start = make([]int32, T+1)
	for t := range byDay {
		sort.Slice(byDay[t], func(i, j int) bool { return byDay[t][i].sym < byDay[t][j].sym })
		set.Start[t] = int32(n)
		n += len(byDay[t])
	}
	set.Start[T] = int32(n)
	for f := range set.X {
		set.X[f] = make([]uint8, n)
	}
	set.Sym, set.Day, set.TurnMed = make([]int32, n), make([]int32, n), make([]float32, n)
	for _, hz := range horizons {
		set.Y[hz.name] = make([]float32, n)
	}
	parallel(T, func(a, b int) {
		for t := a; t < b; t++ {
			rows, o := byDay[t], int(set.Start[t])
			for i, r := range rows {
				set.Sym[o+i], set.Day[o+i], set.TurnMed[o+i] = r.sym, r.day, r.turn
				for h, hz := range horizons {
					set.Y[hz.name][o+i] = r.y[h]
				}
			}
			for f := 0; f < F; f++ {
				if f < nr { // rank within the day: 1..63
					ord := make([]int, 0, len(rows))
					for i := range rows {
						if !isnan(rows[i].x[f]) && !math.IsInf(float64(rows[i].x[f]), 0) {
							ord = append(ord, i)
						}
					}
					sort.Slice(ord, func(i, j int) bool { return rows[ord[i]].x[f] < rows[ord[j]].x[f] })
					for q, i := range ord {
						set.X[f][o+i] = uint8(1 + q*63/len(ord))
					}
					continue
				}
				for i := range rows {
					v := float64(rows[i].x[f])
					switch {
					case v != v:
					case f < nr+3: // market moves: 1 bin = 0.5%, 1%, 2%
						set.X[f][o+i] = clampBin(32 + v*100/[]float64{0.25, 0.5, 1}[f-nr])
					case f == nr+3:
						set.X[f][o+i] = clampBin(1 + v*100*20)
					case f == nr+4:
						set.X[f][o+i] = clampBin(1 + v*62)
					case f < nraw:
						set.X[f][o+i] = clampBin(v)
					default:
						set.X[f][o+i] = clampBin(v / map[bool]float64{true: 2, false: 1}[names[f] == "days_since_results"])
					}
				}
			}
		}
	})
	return set
}

func clampBin(v float64) uint8 { return uint8(math.Max(0, math.Min(63, v))) }

// fwd is the return in % of buying at the open after day t: days == 0 sells at that day's close, else at the open
// `days` sessions later (or the next price there is; if trading stops for good, at the last close). NaN when the
// stock did not trade the next day, could not be bought (locked at one price), or the exit is not known yet.
func (p *Panel) fwd(s, t, days int) float32 {
	T := len(p.Days)
	e := t + 1
	if e >= T || isnan(p.O[s][e]) || p.O[s][e] <= 0 || p.H[s][e] == p.L[s][e] {
		return nan
	}
	in := p.O[s][e]
	if days == 0 {
		return (p.C[s][e]/in - 1) * 100
	}
	x := e + days
	if x >= T {
		return nan
	}
	for k := x; k < T && k < x+10; k++ {
		if !isnan(p.O[s][k]) {
			return (p.O[s][k]/in - 1) * 100
		}
	}
	for k := min(x+9, T-1); k >= e; k-- {
		if !isnan(p.C[s][k]) {
			return (p.C[s][k]/in - 1) * 100
		}
	}
	return nan
}
