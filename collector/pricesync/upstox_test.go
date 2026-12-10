package pricesync

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"stonks/evaluator"
	"stonks/prices"
	"stonks/store"
	"stonks/upstox"
)

type fakeDaily struct {
	data  map[string][]upstox.Candle // by key
	err   map[string]error
	calls []string
}

func (f *fakeDaily) Daily(_ context.Context, key, from, to string) ([]upstox.Candle, error) {
	f.calls = append(f.calls, key+" "+from+".."+to)
	if err := f.err[key]; err != nil {
		return nil, err
	}
	return f.data[key], nil
}

func candle(date string, c float64) upstox.Candle {
	t, _ := time.ParseInLocation("2006-01-02", date, upstox.IST)
	return upstox.Candle{T: t.UTC(), Open: c - 1, High: c + 1, Low: c - 2, Close: c, Volume: 100} // UTC: previous day 18:30
}

func evalDB(t *testing.T) *store.Eval {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "u.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev := store.NewEval(db)
	if err := ev.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	return ev
}

func save(t *testing.T, ev *store.Eval, src, code, isin, date string, c float64) {
	t.Helper()
	b := []prices.DayBar{{Src: src, Code: code, ISIN: isin, Date: date, Open: c, High: c, Low: c, Close: c}}
	if err := ev.SaveDay(context.Background(), src+code, date, "OK", b, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func dates(b []evaluator.Bar) (out []string) {
	for _, x := range b {
		out = append(out, x.Date)
	}
	return out
}

func TestMergeAndCandleDates(t *testing.T) {
	up := CandleBars([]upstox.Candle{candle("2026-12-08", 100), candle("2026-12-07", 99)})
	if up[0].Date != "2026-12-08" || up[1].Date != "2026-12-07" {
		t.Fatalf("candle dates must be IST days: %+v", up)
	}
	if w := CandleBars([]upstox.Candle{candle("2026-11-08", 100), candle("2026-11-07", 99)}); len(w) != 0 {
		t.Errorf("weekend sessions are left out: %+v", w)
	}
	bhav := []evaluator.Bar{{Date: "2026-12-07", Open: 98, High: 100, Low: 97, Close: 99.05}, {Date: "2026-12-08", Open: 99, High: 101, Low: 98, Close: 101}, {Date: "2026-12-09", Open: 101, Close: 102}}
	s := Merge(up, bhav)
	if got := dates(s.Bars); len(got) != 3 || got[0] != "2026-12-07" || got[2] != "2026-12-09" {
		t.Fatalf("sorted union expected: %v", got)
	}
	if s.Upstox != 0 || s.Bhav != 3 || s.Bars[1].Close != 101 || len(s.Adjusted) != 0 {
		t.Errorf("the bhavcopy wins on shared days: %+v", s)
	}
	if len(s.Mismatch) != 1 || s.Mismatch[0] != "2026-12-08" {
		t.Errorf("only 8 Dec differs by more than %.1f%%: %v", MaxCloseDiffPct, s.Mismatch)
	}
}

// Tech Mahindra's 1:1 bonus (ex 30 Nov 2026, real bhavcopy and Upstox prices): Upstox halves the earlier days,
// the bhavcopy does not. Using the raw 1813.90 would show a 48% fall (D-110).
func TestMergeKeepsUpstoxOnAdjustedDays(t *testing.T) {
	up := []evaluator.Bar{{Date: "2026-11-26", Open: 905.1, High: 929, Low: 902.5, Close: 927.4},
		{Date: "2026-11-27", Open: 931.6, High: 934.7, Low: 907, Close: 907},
		{Date: "2026-11-30", Open: 911, High: 950.5, Low: 897.9, Close: 950.5}}
	bhav := []evaluator.Bar{{Date: "2026-11-27", Open: 1863.3, High: 1869.4, Low: 1813.9, Close: 1813.9},
		{Date: "2026-11-30", Open: 911, High: 950.5, Low: 897.9, Close: 950.5}}
	s := Merge(up, bhav)
	if len(s.Bars) != 3 || s.Bars[1].Close != 907 || s.Bars[2].Close != 950.5 {
		t.Fatalf("adjusted day from Upstox: %+v", s.Bars)
	}
	if len(s.Adjusted) != 1 || s.Adjusted[0] != "2026-11-27" || len(s.Mismatch) != 0 || s.Upstox != 2 || s.Bhav != 1 {
		t.Errorf("%+v", s)
	}
}

// Newest day, real prices of 10 Dec 2026: the same high and low, but a provisional open (UHTL) or close
// (INE0T7B01010). The official bhavcopy prices win (D-110).
func TestMergeProvisionalNewestDay(t *testing.T) {
	for _, c := range [][2]evaluator.Bar{
		{{Open: 225.7, High: 230.3, Low: 225.7, Close: 225.7}, {Open: 230.3, High: 230.3, Low: 225.7, Close: 225.7}},
		{{Open: 43, High: 44.2, Low: 42, Close: 42}, {Open: 43, High: 44.2, Low: 42, Close: 43}},
	} {
		s := Merge(c[:1], c[1:])
		if len(s.Bars) != 1 || s.Bars[0] != c[1] || len(s.Adjusted) != 0 {
			t.Errorf("want the bhavcopy bar %+v, got %+v", c[1], s)
		}
	}
	// A bhavcopy row without all prices cannot be used: keep Upstox.
	if s := Merge([]evaluator.Bar{{Open: 43, High: 44, Low: 42, Close: 42}}, []evaluator.Bar{{Close: 43}}); s.Bars[0].Close != 42 || s.Upstox != 1 || s.Bhav != 0 {
		t.Errorf("incomplete row: %+v", s)
	}
}

func TestStockBars(t *testing.T) {
	ctx := context.Background()
	ev := evalDB(t)
	const isin = "INE001A01036"
	save(t, ev, "NSE", "ACME", isin, "2026-12-09", 105)
	save(t, ev, "BSE", "500001", isin, "2026-12-09", 205)
	save(t, ev, "BSE", "500001", isin, "2026-12-10", 206)

	// Upstox NSE: two days; the bhavcopy of NSE adds 9 Dec (the BSE file is not mixed in).
	f := &fakeDaily{data: map[string][]upstox.Candle{"NSE_EQ|" + isin: {candle("2026-12-08", 104), candle("2026-12-04", 103)}}}
	s, err := StockBars(ctx, ev, f, isin, "BSE", "", "500001", "2026-11-01", "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if s.Src != "NSE" || s.Upstox != 2 || s.Bhav != 1 || s.Bars[2].Close != 105 || s.UpErr != nil {
		t.Fatalf("NSE upstox + NSE bhavcopy: %+v", s)
	}

	// NSE unknown at Upstox -> BSE key; BSE bhavcopy wins and fills.
	f = &fakeDaily{err: map[string]error{"NSE_EQ|" + isin: errors.New("upstox http 400")},
		data: map[string][]upstox.Candle{"BSE_EQ|" + isin: {candle("2026-12-09", 205)}}}
	s, _ = StockBars(ctx, ev, f, isin, "BSE", "", "500001", "2026-11-01", "2026-12-10")
	if s.Src != "BSE" || s.Upstox != 0 || s.Bhav != 2 || len(f.calls) != 2 {
		t.Fatalf("BSE fallback: %+v calls %v", s, f.calls)
	}

	// Upstox has nothing at all -> bhavcopy only, by the filing's own exchange code (as FindBars).
	f = &fakeDaily{}
	s, _ = StockBars(ctx, ev, f, isin, "BSE", "", "500001", "2026-11-01", "2026-12-10")
	if s.Src != "BSE" || s.Upstox != 0 || s.Bhav != 2 || !errors.Is(s.UpErr, upstox.ErrNoData) {
		t.Fatalf("bhavcopy only: %+v", s)
	}

	// No client: bhavcopy, Upstox never asked.
	s, _ = StockBars(ctx, ev, nil, isin, "NSE", "ACME", "", "2026-11-01", "2026-12-10")
	if s.Src != "NSE" || s.Bhav != 1 {
		t.Fatalf("no client: %+v", s)
	}

	// No ISIN: Upstox not asked.
	f = &fakeDaily{}
	s, _ = StockBars(ctx, ev, f, "", "NSE", "ACME", "", "2026-11-01", "2026-12-10")
	if len(f.calls) != 0 || s.Bhav != 1 || s.Note() == "" {
		t.Fatalf("no ISIN: %+v calls %v", s, f.calls)
	}
}

func TestIndexBars(t *testing.T) {
	ctx := context.Background()
	ev := evalDB(t)
	save(t, ev, "IDX", "Nifty 50", "", "2026-12-08", 24000)
	save(t, ev, "IDX", "Nifty 50", "", "2026-12-09", 24100)

	f := &fakeDaily{data: map[string][]upstox.Candle{upstox.Nifty50: {candle("2026-12-08", 24000), candle("2026-12-04", 23900)}}}
	s, err := IndexBars(ctx, ev, f, "Nifty 50", "2026-11-01", "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if s.Upstox != 1 || s.Bhav != 2 || len(s.Bars) != 3 || s.Src != "IDX" || len(s.Mismatch) != 0 {
		t.Fatalf("index merged: %+v", s)
	}
	if b := Between(s.Bars, "2026-12-06", "2026-12-08"); len(b) != 1 || b[0].Date != "2026-12-08" {
		t.Errorf("Between: %+v", b)
	}

	// Upstox fails -> index file only.
	f = &fakeDaily{err: map[string]error{upstox.Nifty50: errors.New("timeout")}}
	s, _ = IndexBars(ctx, ev, f, "Nifty 50", "2026-11-01", "2026-12-10")
	if s.Upstox != 0 || s.Bhav != 2 || s.UpErr == nil {
		t.Fatalf("fallback: %+v", s)
	}

	// Another index: Upstox key unknown, never asked.
	f = &fakeDaily{}
	if _, err := IndexBars(ctx, ev, f, "Nifty 500", "2026-11-01", "2026-12-10"); err != nil || len(f.calls) != 0 {
		t.Fatalf("other index must not ask Upstox: %v %v", err, f.calls)
	}
}

// Varvee Global's split (ex 27 Nov 2026) changed the ISIN: the scrip code has both scales in the bhavcopy,
// Upstox has the whole history adjusted under the new ISIN (D-111).
func TestAdjustedBarsAcrossISINChange(t *testing.T) {
	ctx := context.Background()
	ev := evalDB(t)
	save(t, ev, "BSE", "514274", "INE273D01027", "2026-11-25", 54.28)
	save(t, ev, "BSE", "514274", "INE273D01027", "2026-11-26", 52.62)
	save(t, ev, "BSE", "514274", "INE273D01035", "2026-11-27", 21.12)
	flat := func(date string, c float64) upstox.Candle {
		x := candle(date, c)
		x.Open, x.High, x.Low = c, c, c
		return x
	}
	// Upstox lacks 25 Nov: its raw price is at the old scale and must not be mixed in.
	newest := flat("2026-11-27", 21.12)
	newest.Close = 21.5 // provisional
	f := &fakeDaily{data: map[string][]upstox.Candle{"BSE_EQ|INE273D01035": {newest, flat("2026-11-26", 21.05)}}}
	s, err := AdjustedBars(ctx, ev, f, "INE273D01035", "BSE", "", "514274", "2026-11-01", "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if s.Src != "BSE" || len(s.Bars) != 2 || s.Bars[0].Close != 21.05 || s.Bars[1].Close != 21.12 {
		t.Fatalf("adjusted 26 Nov, official 27 Nov, unscalable 25 Nov dropped: %+v", s)
	}

	// Upstox unavailable: the raw series starts again at the jump.
	f = &fakeDaily{err: map[string]error{"BSE_EQ|INE273D01035": errors.New("timeout")}}
	for _, up := range []Daily{f, nil} {
		s, _ = AdjustedBars(ctx, ev, up, "INE273D01035", "BSE", "", "514274", "2026-11-01", "2026-12-01")
		if len(s.Bars) != 1 || s.Bars[0].Date != "2026-11-27" || s.CutAt != "2026-11-27" || s.UpErr == nil {
			t.Fatalf("cut at the jump: %+v", s)
		}
	}
}

func TestSinceJump(t *testing.T) {
	b := func(d string, o, c float64) evaluator.Bar { return evaluator.Bar{Date: d, Open: o, Close: c} }
	if got, cut := SinceJump([]evaluator.Bar{b("1", 100, 100), b("2", 112, 118), b("3", 103, 100)}); len(got) != 3 || cut != "" {
		t.Errorf("ordinary moves stay: %v %q", got, cut)
	}
	if got, cut := SinceJump([]evaluator.Bar{b("1", 100, 100), b("2", 50, 51), b("3", 10, 10), b("4", 10, 11)}); len(got) != 2 || cut != "3" {
		t.Errorf("cut at the last jump: %v %q", got, cut)
	}
}

func TestRangeCache(t *testing.T) {
	f := &fakeDaily{data: map[string][]upstox.Candle{"K": {candle("2026-12-07", 1), candle("2026-12-08", 2), candle("2026-12-09", 3)}},
		err: map[string]error{"BAD": errors.New("http 400")}}
	r := &RangeCache{D: f, From: "2026-11-01", To: "2026-12-31"}
	a, _ := r.Daily(context.Background(), "K", "2026-12-08", "2026-12-08")
	b, _ := r.Daily(context.Background(), "K", "2026-12-07", "2026-12-08")
	if len(a) != 1 || a[0].Close != 2 || len(b) != 2 || len(f.calls) != 1 {
		t.Errorf("one call, sliced: %v %v %v", a, b, f.calls)
	}
	for i := 0; i < 2; i++ {
		if _, err := r.Daily(context.Background(), "BAD", "2026-12-07", "2026-12-08"); err == nil {
			t.Error("the error must be returned")
		}
	}
	if len(f.calls) != 2 {
		t.Errorf("errors are remembered too: %v", f.calls)
	}
}
