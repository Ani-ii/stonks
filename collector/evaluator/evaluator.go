// Package evaluator scores a signal against daily price bars (M4, v1).
//
// v1 handles filings published after the close, before the open, or on a
// non-trading day: entry is the first open the market offers after the filing.
// Filings published during market hours return StatusUnsupported; that case
// needs intraday bars and is added later as one more branch in Evaluate.
// The index bars are the trading calendar, so a stock that simply did not trade on a day is
// not mistaken for a holiday. Pure logic: no database, no network. Feed it bars from any source.
package evaluator

import (
	"math"
	"sort"
	"time"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

const (
	openMin  = 9*60 + 15
	closeMin = 15*60 + 30
)

const (
	StatusOK          = "OK"
	StatusUnsupported = "UNSUPPORTED_BUCKET"
	StatusNoPrices    = "NO_PRICES"
	StatusNotTraded   = "STOCK_NOT_TRADED"
	StatusIlliquid    = "ILLIQUID"
)

const (
	BucketAfterClose  = "after_close"
	BucketPreOpen     = "pre_open"
	BucketMarketHours = "market_hours"
	BucketNonTrading  = "non_trading_day"
)

// Bar is one trading day. Date is YYYY-MM-DD (exchange date).
type Bar struct {
	Date                   string
	Open, High, Low, Close float64
	Volume                 int64
}

type Signal struct {
	Symbol      string
	Direction   string // UP, DOWN, NEUTRAL
	PublishedAt time.Time

	// DayLoaded reports whether the stock's exchange price file of a date is stored. Without the file of the
	// entry day the signal is NO_PRICES (retried): a missing bar is not "did not trade" (D-109), and a bar
	// from Upstox can still be provisional (D-111). nil = every index day is loaded.
	DayLoaded func(date string) bool
}

// PreMove contains features calculated strictly before the entry day.
// Has* fields distinguish unavailable history from a genuine zero value.
type PreMove struct {
	Return1D        float64
	Return5D        float64
	Return20D       float64
	Distance20DHigh float64
	Distance20DLow  float64
	Volatility20D   float64

	HasReturn1D        bool
	HasReturn5D        bool
	HasReturn20D       bool
	HasDistance20DHigh bool
	HasDistance20DLow  bool
	HasVolatility20D   bool
}

type Config struct {
	TargetPct   float64
	StopPct     float64
	CostPct     float64
	NeutralBand float64
	VolDays     int

	MinRelVolume float64
}

func DefaultConfig() Config {
	return Config{TargetPct: 2.5, StopPct: 1.5, CostPct: 0.3, NeutralBand: 1.0, VolDays: 20, MinRelVolume: 0.2}
}

type Result struct {
	Status    string
	Bucket    string
	EntryDate string

	GapPct         float64
	OpenToClosePct float64
	TotalPct       float64

	ExcessGapPct         float64
	ExcessOpenToClosePct float64
	ExcessTotalPct       float64

	RelVolume float64

	// PreMove is computed from stock bars strictly before the entry day.
	PreMove PreMove

	Label string
	Hit   bool

	ExitReason string
	TradePct   float64
}

// Evaluate scores one signal. stock and index are daily bars in any order.
func Evaluate(sig Signal, stock, index []Bar, cfg Config) Result {
	stock, index = sorted(stock), sorted(index)
	if len(stock) == 0 || len(index) == 0 {
		return Result{Status: StatusNoPrices}
	}
	d := sig.PublishedAt.In(ist).Format("2006-01-02")
	m := minutesIST(sig.PublishedAt)
	di := indexOfDate(index, d)

	r := Result{Status: StatusOK}
	var ei int
	switch {
	case di >= 0 && m < openMin:
		r.Bucket, ei = BucketPreOpen, di
	case di >= 0 && m >= closeMin:
		r.Bucket, ei = BucketAfterClose, di+1
	case di >= 0:
		r.Bucket, r.Status = BucketMarketHours, StatusUnsupported
		return r
	default:
		r.Bucket = BucketNonTrading
		ei = firstAfter(index, d)
	}
	if ei < 0 || ei >= len(index) {
		r.Status = StatusNoPrices
		return r
	}
	entryDate := index[ei].Date
	if sig.DayLoaded != nil && !sig.DayLoaded(entryDate) {
		r.Status = StatusNoPrices
		return r
	}
	si := indexOfDate(stock, entryDate)
	if si < 0 {
		r.Status = StatusNotTraded
		return r
	}
	if si == 0 {
		r.Status = StatusNoPrices
		return r
	}

	s, p := stock[si], stock[si-1]
	ip := indexOfDate(index, p.Date)
	if ip < 0 || p.Close <= 0 || s.Open <= 0 {
		r.Status = StatusNoPrices
		return r
	}
	x, y := index[ei], index[ip]

	r.EntryDate = s.Date
	r.PreMove = calculatePreMove(stock, si-1)
	r.GapPct = pct(s.Open, p.Close)
	r.OpenToClosePct = pct(s.Close, s.Open)
	r.TotalPct = pct(s.Close, p.Close)
	r.ExcessGapPct = r.GapPct - pct(x.Open, y.Close)
	r.ExcessOpenToClosePct = r.OpenToClosePct - pct(x.Close, x.Open)
	r.ExcessTotalPct = r.TotalPct - pct(x.Close, y.Close)
	r.RelVolume = relVolume(stock, si, cfg.VolDays)
	r.Label = label(r.ExcessTotalPct, cfg.NeutralBand)
	r.Hit = sig.Direction == r.Label
	r.ExitReason, r.TradePct = trade(sig.Direction, s, cfg)
	if s.High <= s.Low || (cfg.MinRelVolume > 0 && r.RelVolume > 0 && r.RelVolume < cfg.MinRelVolume) {
		r.Status = StatusIlliquid
	}
	return r
}

// calculatePreMove uses bars[0:end] only. end is the final completed bar
// before entry; the entry-day bar is never included.
func calculatePreMove(bars []Bar, end int) PreMove {
	var f PreMove
	if end < 0 || end >= len(bars) {
		return f
	}

	if end >= 1 && bars[end-1].Close > 0 && bars[end].Close > 0 {
		f.Return1D = pct(bars[end].Close, bars[end-1].Close)
		f.HasReturn1D = true
	}
	if end >= 5 && bars[end-5].Close > 0 && bars[end].Close > 0 {
		f.Return5D = pct(bars[end].Close, bars[end-5].Close)
		f.HasReturn5D = true
	}
	if end >= 20 && bars[end-20].Close > 0 && bars[end].Close > 0 {
		f.Return20D = pct(bars[end].Close, bars[end-20].Close)
		f.HasReturn20D = true
	}

	// The trailing 20 trading sessions ending at the previous close.
	if end >= 19 {
		start := end - 19
		high, low := bars[start].High, bars[start].Low
		for i := start + 1; i <= end; i++ {
			if bars[i].High > high {
				high = bars[i].High
			}
			if bars[i].Low < low {
				low = bars[i].Low
			}
		}
		if high > 0 && bars[end].Close > 0 {
			f.Distance20DHigh = pct(bars[end].Close, high)
			f.HasDistance20DHigh = true
		}
		if low > 0 && bars[end].Close > 0 {
			f.Distance20DLow = pct(bars[end].Close, low)
			f.HasDistance20DLow = true
		}
	}

	// Population standard deviation of 20 close-to-close daily returns.
	if end >= 20 {
		returns := make([]float64, 0, 20)
		valid := true
		for i := end - 19; i <= end; i++ {
			if bars[i-1].Close <= 0 || bars[i].Close <= 0 {
				valid = false
				break
			}
			returns = append(returns, pct(bars[i].Close, bars[i-1].Close))
		}
		if valid {
			var mean float64
			for _, v := range returns {
				mean += v
			}
			mean /= float64(len(returns))

			var variance float64
			for _, v := range returns {
				d := v - mean
				variance += d * d
			}
			variance /= float64(len(returns))
			f.Volatility20D = math.Sqrt(variance)
			f.HasVolatility20D = true
		}
	}
	return f
}

// trade simulates entry at the open. If the day's range touches both target
// and stop, daily bars cannot tell which came first: count it as a stop.
func trade(dir string, b Bar, cfg Config) (string, float64) {
	if dir != "UP" && dir != "DOWN" {
		return "no_trade", 0
	}
	var fav, adv, closeMove float64
	if dir == "UP" {
		fav, adv, closeMove = pct(b.High, b.Open), pct(b.Low, b.Open), pct(b.Close, b.Open)
	} else {
		fav, adv, closeMove = -pct(b.Low, b.Open), -pct(b.High, b.Open), -pct(b.Close, b.Open)
	}
	hitT, hitS := fav >= cfg.TargetPct, adv <= -cfg.StopPct
	switch {
	case hitT && hitS:
		return "ambiguous", -cfg.StopPct - cfg.CostPct
	case hitT:
		return "target", cfg.TargetPct - cfg.CostPct
	case hitS:
		return "stop", -cfg.StopPct - cfg.CostPct
	}
	return "close", closeMove - cfg.CostPct
}

func label(excess, band float64) string {
	switch {
	case excess > band:
		return "UP"
	case excess < -band:
		return "DOWN"
	}
	return "NEUTRAL"
}

func relVolume(bars []Bar, entry, n int) float64 {
	if n <= 0 {
		n = 20
	}
	start := entry - n
	if start < 0 {
		start = 0
	}
	var sum float64
	cnt := 0
	for i := start; i < entry; i++ {
		sum += float64(bars[i].Volume)
		cnt++
	}
	if cnt == 0 || sum == 0 {
		return 0
	}
	return float64(bars[entry].Volume) / (sum / float64(cnt))
}

func pct(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return (a/b - 1) * 100
}

func minutesIST(t time.Time) int {
	t = t.In(ist)
	return t.Hour()*60 + t.Minute()
}

func sorted(b []Bar) []Bar {
	c := append([]Bar(nil), b...)
	sort.Slice(c, func(i, j int) bool { return c[i].Date < c[j].Date })
	return c
}

func indexOfDate(bars []Bar, date string) int {
	for i, b := range bars {
		if b.Date == date {
			return i
		}
	}
	return -1
}

func firstAfter(bars []Bar, date string) int {
	for i, b := range bars {
		if b.Date > date {
			return i
		}
	}
	return -1
}

// InMarketHours reports whether t falls inside 09:15-15:30 IST on a weekday. Filings in that window get
// StatusUnsupported from Evaluate, so no paper trade is planned for them (D-098). A weekday exchange
// holiday still counts as market hours here: the trading calendar is only known from price files.
func InMarketHours(t time.Time) bool {
	t = t.In(ist)
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return false
	}
	m := minutesIST(t)
	return m >= openMin && m < closeMin
}
