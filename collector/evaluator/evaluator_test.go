package evaluator

import (
	"math"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func at(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, ist)
}

func flatIndex(dates ...string) []Bar {
	var out []Bar
	for _, d := range dates {
		out = append(out, Bar{Date: d, Open: 1000, High: 1000, Low: 1000, Close: 1000, Volume: 1})
	}
	return out
}

func stockPair(prevClose float64, o, h, l, c float64, vol int64) []Bar {
	return []Bar{
		{Date: "2026-10-27", Open: prevClose, High: prevClose, Low: prevClose, Close: prevClose, Volume: 1000},
		{Date: "2026-10-28", Open: o, High: h, Low: l, Close: c, Volume: vol},
	}
}

var afterClose = Signal{Symbol: "X", Direction: "UP", PublishedAt: at(2026, 10, 27, 19, 13)}

func TestAfterCloseUpTarget(t *testing.T) {
	stock := stockPair(100, 110, 113, 109.5, 112, 3000)
	idx := []Bar{
		{Date: "2026-10-27", Open: 1000, High: 1000, Low: 1000, Close: 1000},
		{Date: "2026-10-28", Open: 1000, High: 1005, Low: 998, Close: 1001},
	}
	r := Evaluate(afterClose, stock, idx, DefaultConfig())
	if r.Status != StatusOK || r.Bucket != BucketAfterClose || r.EntryDate != "2026-10-28" {
		t.Fatalf("bad status/bucket/date: %+v", r)
	}
	if !near(r.GapPct, 10) || !near(r.TotalPct, 12) || !near(r.ExcessTotalPct, 11.9) {
		t.Fatalf("bad moves: %+v", r)
	}
	if r.Label != "UP" || !r.Hit || r.ExitReason != "target" || !near(r.TradePct, 2.2) {
		t.Fatalf("bad label/trade: %+v", r)
	}
	if !near(r.RelVolume, 3) {
		t.Fatalf("rel volume = %v, want 3", r.RelVolume)
	}
}

func TestDownShortTarget(t *testing.T) {
	sig := afterClose
	sig.Direction = "DOWN"
	r := Evaluate(sig, stockPair(100, 100, 100.5, 97, 97.5, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Label != "DOWN" || !r.Hit || r.ExitReason != "target" || !near(r.TradePct, 2.2) {
		t.Fatalf("%+v", r)
	}
}

func TestAmbiguousCountsAsStop(t *testing.T) {
	r := Evaluate(afterClose, stockPair(100, 100, 103, 98, 100, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.ExitReason != "ambiguous" || !near(r.TradePct, -1.8) {
		t.Fatalf("%+v", r)
	}
}

func TestSmallMoveIsNeutralAndExitsAtClose(t *testing.T) {
	r := Evaluate(afterClose, stockPair(100, 100.2, 100.5, 99.8, 100.4, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Label != "NEUTRAL" || r.Hit || r.ExitReason != "close" {
		t.Fatalf("%+v", r)
	}
}

func TestNeutralSignalMakesNoTrade(t *testing.T) {
	sig := afterClose
	sig.Direction = "NEUTRAL"
	r := Evaluate(sig, stockPair(100, 100.2, 100.5, 99.8, 100.4, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.ExitReason != "no_trade" || r.TradePct != 0 || !r.Hit {
		t.Fatalf("%+v", r)
	}
}

func TestMarketHoursUnsupported(t *testing.T) {
	sig := afterClose
	sig.PublishedAt = at(2026, 10, 27, 11, 0)
	r := Evaluate(sig, stockPair(100, 110, 113, 109, 112, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusUnsupported || r.Bucket != BucketMarketHours {
		t.Fatalf("%+v", r)
	}
}

func TestPreOpenEntersSameDay(t *testing.T) {
	sig := afterClose
	sig.PublishedAt = at(2026, 10, 28, 8, 0)
	r := Evaluate(sig, stockPair(100, 105, 106, 104, 105.5, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Bucket != BucketPreOpen || r.EntryDate != "2026-10-28" || !near(r.GapPct, 5) {
		t.Fatalf("%+v", r)
	}
}

func TestSaturdayUsesNextTradingDay(t *testing.T) {
	stock := []Bar{
		{Date: "2026-10-30", Open: 99, High: 101, Low: 98, Close: 100, Volume: 1000},
		{Date: "2026-11-02", Open: 105, High: 106, Low: 104, Close: 105.5, Volume: 1000},
	}
	sig := Signal{Symbol: "X", Direction: "UP", PublishedAt: at(2026, 10, 31, 20, 0)}
	r := Evaluate(sig, stock, flatIndex("2026-10-30", "2026-11-02"), DefaultConfig())
	if r.Bucket != BucketNonTrading || r.EntryDate != "2026-11-02" || !near(r.GapPct, 5) {
		t.Fatalf("%+v", r)
	}
}

func TestNoNextBarMeansNoPrices(t *testing.T) {
	stock := stockPair(100, 110, 113, 109, 112, 1000)[:1]
	r := Evaluate(afterClose, stock, flatIndex("2026-10-27"), DefaultConfig())
	if r.Status != StatusNoPrices {
		t.Fatalf("%+v", r)
	}
}

func TestMissingIndexMeansNoPrices(t *testing.T) {
	r := Evaluate(afterClose, stockPair(100, 110, 113, 109, 112, 1000), nil, DefaultConfig())
	if r.Status != StatusNoPrices {
		t.Fatalf("%+v", r)
	}
}

func TestNoStockBarsMeansNoPricesAndNoBucket(t *testing.T) {
	r := Evaluate(afterClose, nil, flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusNoPrices || r.Bucket != "" {
		t.Fatalf("%+v", r)
	}
}

func TestStockThatDidNotTradeOnEntryDay(t *testing.T) {
	stock := []Bar{{Date: "2026-10-27", Open: 100, High: 100, Low: 100, Close: 100, Volume: 1000}}
	r := Evaluate(afterClose, stock, flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusNotTraded || r.Bucket != BucketAfterClose {
		t.Fatalf("%+v", r)
	}
}

// The index day is known (Upstox, D-108) but the exchange's price file of that day is not stored: retry later
// (NO_PRICES) instead of a final STOCK_NOT_TRADED (D-109).
func TestMissingPriceFileIsNotDidNotTrade(t *testing.T) {
	stock := []Bar{{Date: "2026-10-27", Open: 100, High: 100, Low: 100, Close: 100, Volume: 1000}}
	index := flatIndex("2026-10-27", "2026-10-28")
	for _, c := range []struct {
		loaded bool
		want   string
	}{{false, StatusNoPrices}, {true, StatusNotTraded}} {
		sig, asked := afterClose, ""
		sig.DayLoaded = func(date string) bool { asked = date; return c.loaded }
		r := Evaluate(sig, stock, index, DefaultConfig())
		if r.Status != c.want || r.Bucket != BucketAfterClose || asked != "2026-10-28" {
			t.Errorf("loaded=%v: asked %q, got %+v", c.loaded, asked, r)
		}
	}
	// A bar is there (from Upstox) but the official file is not: still not scored (D-111).
	sig := afterClose
	sig.DayLoaded = func(string) bool { return false }
	if r := Evaluate(sig, stockPair(100, 110, 113, 109, 112, 1000), index, DefaultConfig()); r.Status != StatusNoPrices {
		t.Errorf("provisional entry day: %+v", r)
	}
}

func TestThinStockUsesLastTradedClose(t *testing.T) {
	stock := []Bar{
		{Date: "2026-10-23", Open: 99, High: 101, Low: 98, Close: 100, Volume: 1000},
		{Date: "2026-10-28", Open: 110, High: 111, Low: 109, Close: 110.5, Volume: 1000},
	}
	r := Evaluate(afterClose, stock, flatIndex("2026-10-23", "2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusOK || r.Bucket != BucketAfterClose || r.EntryDate != "2026-10-28" || !near(r.GapPct, 10) {
		t.Fatalf("%+v", r)
	}
}

func TestIlliquidEntryDayIsFlaggedButMeasured(t *testing.T) {
	r := Evaluate(afterClose, stockPair(100, 110, 113, 109.5, 112, 100), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusIlliquid || !near(r.GapPct, 10) || !near(r.RelVolume, 0.1) {
		t.Fatalf("%+v", r)
	}
	r = Evaluate(afterClose, stockPair(100, 100, 100, 100, 100, 1000), flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusIlliquid {
		t.Fatalf("flat bar should be ILLIQUID: %+v", r)
	}
}

func TestNoEarlierBarMeansNoPrices(t *testing.T) {
	stock := []Bar{{Date: "2026-10-28", Open: 110, High: 113, Low: 109, Close: 112, Volume: 1000}}
	r := Evaluate(afterClose, stock, flatIndex("2026-10-27", "2026-10-28"), DefaultConfig())
	if r.Status != StatusNoPrices {
		t.Fatalf("%+v", r)
	}
}

func TestPreMoveFeaturesUseOnlyPreEntryBars(t *testing.T) {
	stock := []Bar{
		{Date: "2026-09-01", Open: 100, High: 101, Low: 99, Close: 100, Volume: 1000},
		{Date: "2026-09-02", Open: 100, High: 102, Low: 99, Close: 101, Volume: 1100},
		{Date: "2026-09-03", Open: 101, High: 103, Low: 100, Close: 102, Volume: 1200},
		{Date: "2026-09-04", Open: 102, High: 104, Low: 101, Close: 103, Volume: 1300},
		{Date: "2026-09-05", Open: 103, High: 105, Low: 102, Close: 104, Volume: 1400},
		{Date: "2026-09-08", Open: 104, High: 106, Low: 103, Close: 105, Volume: 1500},
		{Date: "2026-09-09", Open: 105, High: 200, Low: 50, Close: 180, Volume: 999999},
	}
	f := calculatePreMove(stock, 5)
	if !f.HasReturn1D || !near(f.Return1D, (105.0/104.0-1)*100) {
		t.Fatalf("bad 1D return: %+v", f)
	}
	if !f.HasReturn5D || !near(f.Return5D, 5) {
		t.Fatalf("bad 5D return: %+v", f)
	}
	if f.HasReturn20D || f.HasVolatility20D {
		t.Fatalf("20D features should be unavailable: %+v", f)
	}
	// Only six pre-entry bars are available here, so a 20-session
	// high/low range must remain unavailable. The separate 20-session
	// test verifies that these fields become available with enough history.
	if f.HasDistance20DHigh || f.HasDistance20DLow {
		t.Fatalf("20-session range should be unavailable with only six bars: %+v", f)
	}
}

func TestPreMoveTwentyDayFeatures(t *testing.T) {
	var bars []Bar
	for i := 0; i <= 20; i++ {
		close := 100.0 + float64(i)
		date := time.Date(2026, 9, 1, 0, 0, 0, 0, ist).AddDate(0, 0, i).Format("2006-01-02")
		bars = append(bars, Bar{
			Date: date, Open: close, High: close + 1,
			Low: close - 1, Close: close, Volume: 1000,
		})
	}
	f := calculatePreMove(bars, 20)
	if !f.HasReturn20D || !near(f.Return20D, 20) {
		t.Fatalf("bad 20D return: %+v", f)
	}
	if !f.HasVolatility20D || f.Volatility20D < 0 {
		t.Fatalf("bad 20D volatility: %+v", f)
	}
	if !f.HasDistance20DHigh || !f.HasDistance20DLow {
		t.Fatalf("missing 20D range features: %+v", f)
	}
}
