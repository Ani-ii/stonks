package main

import (
	"archive/zip"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Panel holds the daily data of all stocks, [symbol][day], prices adjusted for splits and bonuses.
type Panel struct {
	Days       []string // YYYY-MM-DD
	Syms       []string
	ID         map[string]int
	O, H, L, C [][]float32
	VW         [][]float32 // average traded price
	Turn       [][]float32 // Rs lakh
	Trades     [][]float32
	Deliv      [][]float32 // % delivered
	EQ         [][]bool    // traded in series EQ that day
	Raw        [][]float32 // unadjusted close
	Flags      [][]uint32  // announcement flags of the day
	NAnn       [][]uint8
	NO, NC     []float64 // Nifty 50 open, close
	Log        []string
}

// KeepCrashes counts every unexplained overnight fall as a real loss (worst case: demergers are then losses too).
var KeepCrashes = os.Getenv("KEEP_CRASHES") != ""

// LastDay seals everything later: in validation mode the test years are never read.
var LastDay string

var nan = float32(math.NaN())

func isnan(x float32) bool { return x != x }

func pf(s string) float32 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return nan
	}
	return float32(v)
}

func Load(dir string) *Panel {
	files, _ := filepath.Glob(filepath.Join(dir, "raw", "eq_*.csv"))
	sort.Strings(files)
	p := &Panel{ID: map[string]int{}}
	var use []string
	for _, f := range files {
		if st, _ := os.Stat(f); st.Size() > 1000 {
			d := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "eq_"), ".csv")
			// On some holidays the archive serves the previous session's file again: not a trading day.
			want, _ := time.Parse("20060102", d)
			if LastDay != "" && want.Format("2006-01-02") > LastDay {
				continue
			}
			if b, _ := os.ReadFile(f); strings.Count(string(b), want.Format("02-Jan-2006")) < 500 {
				p.logf("%s: no file of its own date (holiday), skipped", d)
				continue
			}
			p.Days = append(p.Days, d[:4]+"-"+d[4:6]+"-"+d[6:])
			use = append(use, f)
		}
	}
	T := len(p.Days)
	row := func() []float32 {
		r := make([]float32, T)
		for i := range r {
			r[i] = nan
		}
		return r
	}
	stale := 0
	for t, f := range use {
		b, err := os.ReadFile(f)
		if err != nil {
			panic(err)
		}
		lines := strings.Split(string(b), "\n")
		want, _ := time.Parse("2006-01-02", p.Days[t])
		for _, l := range lines[1:] {
			c := strings.Split(l, ",")
			if len(c) < 15 {
				continue
			}
			ser := strings.TrimSpace(c[1])
			if ser != "EQ" && ser != "BE" {
				continue
			}
			if strings.TrimSpace(c[2]) != want.Format("02-Jan-2006") {
				stale++
				continue
			}
			sym := strings.TrimSpace(c[0])
			s, ok := p.ID[sym]
			if !ok {
				s = len(p.Syms)
				p.ID[sym] = s
				p.Syms = append(p.Syms, sym)
				for _, a := range []*[][]float32{&p.O, &p.H, &p.L, &p.C, &p.VW, &p.Turn, &p.Trades, &p.Deliv, &p.Raw} {
					*a = append(*a, row())
				}
				p.EQ = append(p.EQ, make([]bool, T))
				p.Flags = append(p.Flags, make([]uint32, T))
				p.NAnn = append(p.NAnn, make([]uint8, T))
			}
			if o := pf(c[4]); o > 0 && (ser == "EQ" || isnan(p.O[s][t])) {
				p.O[s][t], p.H[s][t], p.L[s][t], p.C[s][t] = o, pf(c[5]), pf(c[6]), pf(c[8])
				p.Raw[s][t], p.VW[s][t], p.Turn[s][t], p.Trades[s][t], p.Deliv[s][t] = pf(c[8]), pf(c[9]), pf(c[11]), pf(c[12]), pf(c[14])
				p.EQ[s][t] = ser == "EQ"
			}
		}
	}
	p.logf("%d days %s..%s, %d symbols, %d rows with a wrong date skipped", T, p.Days[0], p.Days[T-1], len(p.Syms), stale)
	p.NO, p.NC = make([]float64, T), make([]float64, T)
	miss := 0
	for t, d := range p.Days {
		p.NO[t], p.NC[t] = math.NaN(), math.NaN()
		b, _ := os.ReadFile(filepath.Join(dir, "raw", "idx_"+strings.ReplaceAll(d, "-", "")+".csv"))
		for _, l := range strings.Split(string(b), "\n") {
			c := strings.Split(l, ",")
			if len(c) > 5 && strings.EqualFold(strings.TrimSpace(c[0]), "Nifty 50") {
				p.NO[t], p.NC[t] = float64(pf(c[2])), float64(pf(c[5]))
			}
		}
		if p.NC[t] != p.NC[t] {
			miss++
		}
	}
	p.logf("Nifty 50 missing on %d days", miss)
	p.bundles(dir)
	return p
}

func (p *Panel) logf(f string, a ...any) { p.Log = append(p.Log, fmt.Sprintf(f, a...)) }

var (
	reSplit = regexp.MustCompile(`F(?:V|\.V\.)? ?SP?L?I?T?\w* ?(?:FRM|FROM)? ?R[SE]\.? ?([\d.]+)(?:/-)? ?TO ?R[SE]\.? ?([\d.]+)`)
	reBonus = regexp.MustCompile(`BONUS[^\d]{0,4}(\d+) ?: ?(\d+)`)
	reCons  = regexp.MustCompile(`CN?SLD\w* ?(?:FRM|FROM)? ?R[SE]\.? ?([\d.]+)(?:/-)? ?TO ?R[SE]\.? ?([\d.]+)`)
)

func factor(purpose string) float64 {
	u := strings.ToUpper(purpose)
	f := 1.0
	if m := reSplit.FindStringSubmatch(u); m != nil {
		a, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseFloat(m[2], 64)
		if a > 0 && b > 0 && b < a {
			f *= b / a
		}
	}
	if m := reCons.FindStringSubmatch(u); m != nil {
		a, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseFloat(m[2], 64)
		if a > 0 && b > a {
			f *= b / a
		}
	}
	if !strings.Contains(u, "NCRPS") && !strings.Contains(u, "DEB") {
		if m := reBonus.FindStringSubmatch(u); m != nil {
			a, _ := strconv.ParseFloat(m[1], 64)
			b, _ := strconv.ParseFloat(m[2], 64)
			if a > 0 && b > 0 {
				f *= b / (a + b)
			}
		}
	}
	return f
}

// Announcement flags, from the text of the exchange's daily announcement file.
var flagRules = []struct{ name, re string }{
	{"results", `financial result|unaudited|audited result|quarterly result`},
	{"board_outcome", `outcome of board`},
	{"order", `bagging|receiving of order|award of|awarded|order worth|letter of award|work order|new order|secured (an )?order|received (an )?order|contract`},
	{"dividend", `dividend`},
	{"buyback", `buy ?back`},
	{"bonus_split", `bonus|stock split|sub-?division`},
	{"fundraise", `fund raising|qualified institution|preferential|rights issue|raising of fund|warrants`},
	{"acquire", `acqui|takeover|stake`},
	{"rating", `credit rating|rating`},
	{"resign", `resign|cessation`},
	{"appoint", `appoint|change in director|change in management`},
	{"press", `press release|media release`},
	{"meet", `analyst|investor meet|investor presentation|concall|conference call`},
	{"clarify", `clarification|spurt in volume|movement in price|increase in volume`},
	{"litigation", `litigation|penalt|show cause|tax demand|income tax|gst\b|search and seizure|fraud`},
	{"insider", `insider trading|regulation 7\(2\)|sast|regulation 29|pledge|encumbr`},
	{"allot", `allotment|esop|esos|stock option`},
	{"capacity", `commission|capacity|commence|plant|expansion|inaugurat`},
	{"usfda", `usfda|us ?fda|andas?\b|fda approval`},
	{"agreement", `agreement|memorandum of understanding|mou\b|joint venture|collaborat|partnership`},
	{"merger", `amalgamation|demerger|merger|scheme of arrangement`},
	{"distress", `default|insolvency|nclt|liquidat|one time settlement|disruption|fire\b|strike\b`},
	{"update", `general update|: updates`},
	{"meeting", `general meeting|postal ballot|agm\b|egm\b`},
}

var reAnn = regexp.MustCompile(`^(.{2,120}?)\s+([A-Z0-9][A-Z0-9&\-]*)\s+: (.*)$`)

// Ann is one announcement, for the text studies.
type Ann struct {
	Sym, Day int
	Text     string
}

var Anns []Ann

func (p *Panel) bundles(dir string) {
	res := make([]*regexp.Regexp, len(flagRules))
	for i, r := range flagRules {
		res[i] = regexp.MustCompile(`\b(?:` + r.re + `)`)
	}
	type ca struct {
		sym int
		ex  string
		f   float64
	}
	cas := map[string]ca{}
	dayIx := map[string]int{}
	for t, d := range p.Days {
		dayIx[d] = t
	}
	have, nann := 0, 0
	type parsed struct {
		anns []Ann
		fl   []uint32
		cas  []ca
		ok   bool
	}
	out := make([]parsed, len(p.Days))
	parallel(len(p.Days), func(a, b int) {
		for t := a; t < b; t++ {
			z, err := zip.OpenReader(filepath.Join(dir, "pr", "PR"+strings.ReplaceAll(p.Days[t], "-", "")+".zip"))
			if err != nil {
				continue
			}
			out[t].ok = true
			for _, f := range z.File {
				n := strings.ToLower(filepath.Base(f.Name))
				if !strings.HasPrefix(n, "an") && !strings.HasPrefix(n, "bc") {
					continue
				}
				rc, err := f.Open()
				if err != nil {
					continue
				}
				raw, _ := io.ReadAll(rc)
				rc.Close()
				if n[:2] == "bc" {
					for _, l := range strings.Split(string(raw), "\n") {
						c := strings.Split(l, ",")
						if len(c) < 10 {
							continue
						}
						s, ok := p.ID[strings.TrimSpace(c[1])]
						if !ok {
							continue
						}
						fa := factor(c[9])
						if fa == 1 {
							continue
						}
						ex := strings.TrimSpace(c[6])
						if tm, err := time.Parse("02/01/2006", ex); err == nil {
							ex = tm.Format("2006-01-02")
						}
						out[t].cas = append(out[t].cas, ca{s, ex, fa})
					}
					continue
				}
				var cur *Ann
				flush := func() {
					if cur != nil {
						low := strings.ToLower(cur.Text)
						var fl uint32
						for i, re := range res {
							if re.MatchString(low) {
								fl |= 1 << i
							}
						}
						out[t].anns = append(out[t].anns, *cur)
						out[t].fl = append(out[t].fl, fl)
					}
					cur = nil
				}
				for _, l := range strings.Split(string(raw), "\n") {
					l = strings.TrimRight(l, "\r ")
					if m := reAnn.FindStringSubmatch(l); m != nil {
						if s, ok := p.ID[m[2]]; ok {
							flush()
							cur = &Ann{s, t, m[3]}
							continue
						}
						if strings.Contains(l, " : ") && strings.Contains(l, "Limited ") {
							flush() // another listed entity we do not track
							continue
						}
					}
					if cur != nil && len(cur.Text) < 2000 {
						cur.Text += " " + l
					}
				}
				flush()
			}
			z.Close()
		}
	})
	for t := range out {
		if out[t].ok {
			have++
		}
		for i, a := range out[t].anns {
			p.Flags[a.Sym][t] |= out[t].fl[i]
			if p.NAnn[a.Sym][t] < 255 {
				p.NAnn[a.Sym][t]++
			}
			nann++
		}
		Anns = append(Anns, out[t].anns...)
		for _, c := range out[t].cas {
			cas[fmt.Sprint(c.sym, c.ex, int(c.f*1000))] = c
		}
	}
	p.logf("PR bundles on %d of %d days, %d announcements of tracked stocks", have, len(p.Days), nann)

	// Apply splits and bonuses, but only when the opening price confirms them.
	applied, unconfirmed := 0, 0
	keys := make([]string, 0, len(cas))
	for k := range cas {
		keys = append(keys, k)
	}
	// In date order: a later split must not have rescaled the opening price that confirms an earlier one.
	sort.Slice(keys, func(i, j int) bool {
		a, b := cas[keys[i]], cas[keys[j]]
		if a.ex != b.ex {
			return a.ex < b.ex
		}
		return keys[i] < keys[j]
	})
	lastAt := map[int]int{}
	for _, k := range keys {
		c := cas[k]
		t, ok := dayIx[c.ex]
		if !ok { // ex-date without trading: the next session
			t = sort.SearchStrings(p.Days, c.ex)
		}
		for t < len(p.Days) && isnan(p.O[c.sym][t]) {
			t++
		}
		q := t - 1
		for q >= 0 && isnan(p.C[c.sym][q]) {
			q--
		}
		if t >= len(p.Days) || q < 0 {
			continue
		}
		obs := float64(p.O[c.sym][t]) / float64(p.Raw[c.sym][q])
		if math.Abs(math.Log(obs/c.f)) > 0.25 {
			unconfirmed++
			continue
		}
		if at, done := lastAt[c.sym]; done && at == t { // the same action, worded twice
			continue
		}
		lastAt[c.sym] = t
		p.scale(c.sym, t, c.f)
		applied++
	}
	// Anything still jumping overnight by more than the 20% price band is a demerger, rights issue or a missed
	// action. The overnight move is set to zero: neither a gain nor a loss.
	neutral := 0
	for s := range p.Syms {
		q := -1
		for t := range p.Days {
			if isnan(p.O[s][t]) {
				continue
			}
			if q >= 0 {
				r := float64(p.O[s][t]) / float64(p.C[s][q])
				if KeepCrashes && r < 0.785 {
					q = t
					continue
				}
				if (r < 0.785 || r > 1.25) && t-q <= 10 {
					p.scale(s, t, r)
					neutral++
				}
			}
			q = t
		}
	}
	p.logf("splits/bonuses applied %d, announced but not confirmed by the price %d, other overnight jumps neutralised %d", applied, unconfirmed, neutral)
}

func (p *Panel) scale(s, t int, f float64) {
	for k := 0; k < t; k++ {
		for _, a := range [][]float32{p.O[s], p.H[s], p.L[s], p.C[s], p.VW[s]} {
			a[k] *= float32(f)
		}
	}
}
