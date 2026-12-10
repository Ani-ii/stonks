package main

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
)

var cost = map[string]float64{"T1": 0.30, "T5": 0.45, "T20": 0.45}
var hold = map[string]int{"T1": 0, "T5": 5, "T20": 20}
var clip = map[string]float64{"T1": 8, "T5": 15, "T20": 30}

func (s *Set) cols(kind string) []int {
	var out []int
	for i, n := range s.Names {
		filing := strings.HasPrefix(n, "f_") || n == "n_ann" || strings.Contains(n, "results")
		if kind == "price" && filing {
			continue
		}
		out = append(out, i)
	}
	return out
}

// walk scores every row of days [from, to) with models refitted at each quarter start on rows whose target was
// already known by then. Target: return minus the day's universe average, clipped.
func (s *Set) walk(p *Panel, target, kind string, from, to int, pr Params) ([]float32, *Model) {
	y := s.Y[target]
	ya := make([]float32, len(y))
	for t := 0; t < len(p.Days); t++ {
		m, n := 0.0, 0.0
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			if !isnan(y[r]) {
				m += float64(y[r])
				n++
			}
		}
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			c := clip[target]
			ya[r] = float32(math.Max(-c, math.Min(c, float64(y[r])-m/math.Max(n, 1))))
		}
	}
	cols := s.cols(kind)
	X := make([][]uint8, len(cols))
	for i, c := range cols {
		X[i] = s.X[c]
	}
	score := make([]float32, len(y))
	for i := range score {
		score[i] = nan
	}
	var last *Model
	q := func(t int) int { d := dayTime(p.Days[t]); return d.Year()*4 + (int(d.Month())-1)/3 }
	for t := from; t < to; {
		e := t
		for e < to && q(e) == q(t) {
			e++
		}
		var rows []int32
		lim := t - hold[target] - 1 // the exit of day lim's trade is at or before the open of day t
		for d := 0; d < lim; d++ {
			for r := s.Start[d]; r < s.Start[d+1]; r++ {
				if !isnan(y[r]) {
					rows = append(rows, r)
				}
			}
		}
		last = Train(X, ya, rows, pr)
		a, b := int(s.Start[t]), int(s.Start[e])
		parallel(b-a, func(u, v int) {
			for r := a + u; r < a+v; r++ {
				score[r] = last.Predict(X, int32(r))
			}
		})
		t = e
	}
	return score, last
}

type Res struct {
	Name                    string
	Days, Trades            int
	Gross, Net, Excess      float64 // mean % per trade day cohort; Excess = gross minus universe
	TNet, TExNet, Win       float64
	ByYear                  map[string][2]float64 // net, excess net
	Unfilled                float64
	NetRoll, TRoll, TExRoll float64 // cost only on names that were not already held one holding period ago
	ExRoll, Turnover        float64
	series, exSeries        []float64
	at                      []int // day of each cohort
}

// port buys the K best rows of each day (score, highest first; dir -1 = short the lowest) among stocks with the
// given median turnover. Picks that could not be bought count as no trade.
func (s *Set) port(p *Panel, name, target string, score []float32, K int, minTurnLakh float64, dir float64, from, to int) Res {
	y := s.Y[target]
	res := Res{Name: name, ByYear: map[string][2]float64{}}
	yr := map[string][][2]float64{}
	var gross, net, ex, roll, exRoll []float64
	held := map[int]map[int32]bool{}
	turn := 0.0
	wins, unf, picks := 0, 0, 0
	for t := from; t < to && t+1+hold[target] < len(p.Days); t++ {
		var c []int32
		m, n := 0.0, 0.0
		for r := s.Start[t]; r < s.Start[t+1]; r++ {
			if float64(s.TurnMed[r]) < minTurnLakh {
				continue
			}
			if !isnan(y[r]) {
				m += float64(y[r])
				n++
			}
			if !isnan(score[r]) {
				c = append(c, r)
			}
		}
		if len(c) == 0 || n < 50 {
			continue
		}
		sort.Slice(c, func(i, j int) bool {
			if score[c[i]] != score[c[j]] {
				return float64(score[c[i]])*dir > float64(score[c[j]])*dir
			}
			return hash(c[i]) < hash(c[j])
		})
		c = c[:min(K, len(c))]
		g, k := 0.0, 0
		now, was, fresh := map[int32]bool{}, held[t-hold[target]], 0
		for _, r := range c {
			now[s.Sym[r]] = true
			if hold[target] == 0 || !was[s.Sym[r]] {
				fresh++
			}
			picks++
			if isnan(y[r]) {
				unf++
				continue
			}
			v := float64(y[r]) * dir
			g += v
			k++
			if v > cost[target] {
				wins++
			}
		}
		held[t] = now
		delete(held, t-hold[target]-1)
		if k == 0 {
			continue
		}
		g /= float64(k)
		res.Trades += k
		res.at = append(res.at, t)
		gross = append(gross, g)
		net = append(net, g-cost[target])
		rc := cost[target] * float64(fresh) / float64(len(c))
		turn += float64(fresh) / float64(len(c))
		roll = append(roll, g-rc)
		exRoll = append(exRoll, g-rc-dir*m/n)
		ex = append(ex, g-cost[target]-dir*m/n)
		Y := p.Days[t][:4]
		yr[Y] = append(yr[Y], [2]float64{g - cost[target], g - cost[target] - dir*m/n})
	}
	lag := hold[target]
	res.Days, res.Gross, res.Net, res.Excess = len(net), mean(gross), mean(net), mean(ex)
	res.TNet, res.TExNet = tNW(net, lag), tNW(ex, lag)
	res.NetRoll, res.TRoll, res.ExRoll, res.TExRoll = mean(roll), tNW(roll, lag), mean(exRoll), tNW(exRoll, lag)
	res.Turnover = turn / float64(max(1, len(net)))
	res.Win = float64(wins) / float64(max(1, res.Trades))
	res.Unfilled = float64(unf) / float64(max(1, picks))
	for k, v := range yr {
		var a, b []float64
		for _, q := range v {
			a, b = append(a, q[0]), append(b, q[1])
		}
		res.ByYear[k] = [2]float64{mean(a), mean(b)}
	}
	res.series, res.exSeries = net, ex
	return res
}

func hash(x int32) uint32 { return uint32(x) * 2654435761 }

func (r Res) String() string {
	var ys []string
	for k := range r.ByYear {
		ys = append(ys, k)
	}
	sort.Strings(ys)
	b := ""
	for _, k := range ys {
		b += fmt.Sprintf(" %s:%+.2f/%+.2f", k[2:], r.ByYear[k][0], r.ByYear[k][1])
	}
	return fmt.Sprintf("%-44s days %4d trades %6d gross %+.3f net %+.3f (t %+.1f) net-vs-universe %+.3f (t %+.1f) win %.0f%% unfilled %.0f%% | rolled: turnover %.0f%% net %+.3f (t %+.1f) vs-universe %+.3f (t %+.1f) |%s",
		r.Name, r.Days, r.Trades, r.Gross, r.Net, r.TNet, r.Excess, r.TExNet, 100*r.Win, 100*r.Unfilled, 100*r.Turnover, r.NetRoll, r.TRoll, r.ExRoll, r.TExRoll, b)
}

// feat turns one feature column into a score.
func (s *Set) feat(name string, sign float32) []float32 {
	for i, n := range s.Names {
		if n == name {
			out := make([]float32, len(s.Sym))
			for r := range out {
				if v := s.X[i][r]; v == 0 {
					out[r] = nan
				} else {
					out[r] = sign * float32(v)
				}
			}
			return out
		}
	}
	panic(name)
}

func (s *Set) random(seed int64) []float32 {
	rng := rand.New(rand.NewSource(seed))
	out := make([]float32, len(s.Sym))
	for i := range out {
		out[i] = rng.Float32()
	}
	return out
}

// scramble permutes the returns within each day: any profit found after this is a bug.
func (s *Set) scramble(p *Panel) {
	rng := rand.New(rand.NewSource(7))
	for _, y := range s.Y {
		for t := range p.Days {
			a := y[s.Start[t]:s.Start[t+1]]
			rng.Shuffle(len(a), func(i, j int) { a[i], a[j] = a[j], a[i] })
		}
	}
}

func (p *Panel) day(d string) int { return sort.SearchStrings(p.Days, d) }
