package evaluator

import (
	"sort"
	"strings"
)

// Scorecard v2 (D-082, D-083). Works on rows already joined in the store; pure so it can be tested.
//
// Population steps, in this order, each one counted so nothing is removed silently:
//  1. Dedupe (Q-16): rows with the same company key and the same entry date are one event. The row
//     published first is kept (ties: lowest signal id), i.e. the signal a live user would have seen first.
//  2. Only status OK rows are scored (other statuses are counted).
//  3. Rows carrying a rejecting flag are excluded from the headline and counted by reason. These are
//     the flags where code forced the signal to NEUTRAL because the figures could not be trusted (D-076, D-077).
//
// Every rate in a group (model, always-UP/DOWN/NEUTRAL, profit-up) is computed on exactly the same rows.

// RejectingFlags, in reporting priority order. Other flags (mixed_profit_revenue, revenue_unverified,
// ebitda_unverified) keep the signal in the headline and are only counted.
var RejectingFlags = []string{
	"figure_not_in_text",
	"stale_period",
	"period_in_future",
	"implausible_change",
	"results_without_text",
	"no_comparable_figures",
}

// ScoredRow is one signal with its outcome.
type ScoredRow struct {
	SignalID    int64
	CompanyKey  string // normalised company name; same key on both exchanges
	PublishedMs int64
	EntryDate   string
	Status      string
	Bucket      string
	Direction   string // UP, DOWN, NEUTRAL (signal)
	Label       string // actual direction
	Hit         bool
	ExitReason  string
	TradePct    float64
	Flags       []string
	IsResults   bool
	// Net profit figures as the model extracted them (nil when absent), for the profit-up baseline.
	ProfitCurrent, ProfitYearAgo *float64
}

// ProfitBaseline is the "profit up -> UP" rule (D-075 item 2): UP if net profit is above the year-ago
// figure, DOWN if below, NEUTRAL if either figure is missing or they are equal. No threshold, on purpose:
// it is the naive rule, unlike the code direction's +-10% (D-076).
func ProfitBaseline(r ScoredRow) string {
	if r.ProfitCurrent == nil || r.ProfitYearAgo == nil {
		return "NEUTRAL"
	}
	switch c, y := *r.ProfitCurrent, *r.ProfitYearAgo; {
	case c > y:
		return "UP"
	case c < y:
		return "DOWN"
	}
	return "NEUTRAL"
}

type DirLine struct {
	Direction    string
	N, Hits      int
	Trades, Wins int
	SumTradePct  float64
}

func (d DirLine) AvgTradePct() float64 {
	if d.Trades == 0 {
		return 0
	}
	return d.SumTradePct / float64(d.Trades)
}

type Group struct {
	Name       string
	N, Hits    int
	Labels     map[string]int // actual directions; always-X baseline hits = Labels[X]
	ProfitHits int            // profit-up baseline hits on the same rows
	ProfitN    int            // rows where the profit baseline had both figures (the rest predict NEUTRAL)
	ByDir      []DirLine
}

type Card struct {
	Total       int            // rows read
	Status      map[string]int // after dedupe
	Duplicates  int            // rows collapsed by dedupe
	DupDisagree int            // duplicate groups whose signals disagreed on direction
	Excluded    map[string]int // OK rows removed from the headline, by first rejecting flag
	SoftFlags   map[string]int // flags on headline rows (kept)
	Groups      []Group        // headline, then results / non-results, then buckets
}

func flagSet(r ScoredRow) map[string]bool {
	m := map[string]bool{}
	for _, f := range r.Flags {
		if f = strings.TrimSpace(f); f != "" {
			m[f] = true
		}
	}
	return m
}

// Dedupe keeps one row per (company, entry date); rows without either pass through unchanged.
// Returns kept rows (in input order), the number dropped and how many groups disagreed on direction.
func Dedupe(rows []ScoredRow) (kept []ScoredRow, dropped, disagree int) {
	type key struct{ c, d string }
	best := map[key]int{}
	dirs := map[key]map[string]bool{}
	for i, r := range rows {
		if r.CompanyKey == "" || r.EntryDate == "" {
			continue
		}
		k := key{r.CompanyKey, r.EntryDate}
		if dirs[k] == nil {
			dirs[k] = map[string]bool{}
		}
		dirs[k][r.Direction] = true
		j, ok := best[k]
		if !ok || r.PublishedMs < rows[j].PublishedMs || (r.PublishedMs == rows[j].PublishedMs && r.SignalID < rows[j].SignalID) {
			best[k] = i
		}
	}
	for i, r := range rows {
		if r.CompanyKey == "" || r.EntryDate == "" {
			kept = append(kept, r)
			continue
		}
		k := key{r.CompanyKey, r.EntryDate}
		if best[k] == i {
			kept = append(kept, r)
		} else {
			dropped++
		}
	}
	for _, d := range dirs {
		if len(d) > 1 {
			disagree++
		}
	}
	return kept, dropped, disagree
}

func newGroup(name string) *Group { return &Group{Name: name, Labels: map[string]int{}} }

func (g *Group) add(r ScoredRow) {
	g.N++
	if r.Hit {
		g.Hits++
	}
	g.Labels[r.Label]++
	if r.ProfitCurrent != nil && r.ProfitYearAgo != nil {
		g.ProfitN++
	}
	if ProfitBaseline(r) == r.Label {
		g.ProfitHits++
	}
	i := -1
	for j := range g.ByDir {
		if g.ByDir[j].Direction == r.Direction {
			i = j
		}
	}
	if i < 0 {
		g.ByDir = append(g.ByDir, DirLine{Direction: r.Direction})
		i = len(g.ByDir) - 1
	}
	d := &g.ByDir[i]
	d.N++
	if r.Hit {
		d.Hits++
	}
	if r.ExitReason != "no_trade" {
		d.Trades++
		d.SumTradePct += r.TradePct
		if r.TradePct > 0 {
			d.Wins++
		}
	}
}

// BuildCard applies dedupe, status and flag filters and fills the groups.
func BuildCard(rows []ScoredRow) Card {
	c := Card{Total: len(rows), Status: map[string]int{}, Excluded: map[string]int{}, SoftFlags: map[string]int{}}
	kept, dropped, disagree := Dedupe(rows)
	c.Duplicates, c.DupDisagree = dropped, disagree

	all, res, non := newGroup("all eligible"), newGroup("results filings"), newGroup("non-results filings")
	buckets := map[string]*Group{}
	var bucketNames []string
	for _, r := range kept {
		c.Status[r.Status]++
		if r.Status != StatusOK {
			continue
		}
		fs := flagSet(r)
		rejected := ""
		for _, f := range RejectingFlags {
			if fs[f] {
				rejected = f
				break
			}
		}
		if rejected != "" {
			c.Excluded[rejected]++
			continue
		}
		for f := range fs {
			c.SoftFlags[f]++
		}
		all.add(r)
		if r.IsResults {
			res.add(r)
		} else {
			non.add(r)
		}
		b := buckets[r.Bucket]
		if b == nil {
			b = newGroup("bucket " + r.Bucket)
			buckets[r.Bucket] = b
			bucketNames = append(bucketNames, r.Bucket)
		}
		b.add(r)
	}
	sort.Strings(bucketNames)
	c.Groups = append(c.Groups, *all, *res, *non)
	for _, n := range bucketNames {
		c.Groups = append(c.Groups, *buckets[n])
	}
	for i := range c.Groups {
		sort.Slice(c.Groups[i].ByDir, func(a, b int) bool { return c.Groups[i].ByDir[a].Direction < c.Groups[i].ByDir[b].Direction })
	}
	return c
}
