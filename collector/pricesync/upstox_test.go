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
	bhav := []evaluator.Bar{{Date: "2026-12-07", Close: 99.05}, {Date: "2026-12-08", Close: 101}, {Date: "2026-12-09", Close: 102}}
	s := Merge(up, bhav)
	if got := dates(s.Bars); len(got) != 3 || got[0] != "2026-12-07" || got[2] != "2026-12-09" {
		t.Fatalf("sorted union expected: %v", got)
	}
	if s.Upstox != 2 || s.Bhav != 1 || s.Bars[1].Close != 100 {
		t.Errorf("Upstox wins on shared days, bhavcopy fills the rest: %+v", s)
	}
	if len(s.Mismatch) != 1 || s.Mismatch[0] != "2026-12-08" {
		t.Errorf("only 8 Dec differs by more than %.1f%%: %v", MaxCloseDiffPct, s.Mismatch)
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
	f := &fakeDaily{data: map[string][]upstox.Candle{"NSE_EQ|" + isin: {candle("2026-12-08", 104), candle("2026-12-05", 103)}}}
	s, err := StockBars(ctx, ev, f, isin, "BSE", "", "500001", "2026-11-01", "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if s.Src != "NSE" || s.Upstox != 2 || s.Bhav != 1 || s.Bars[2].Close != 105 || s.UpErr != nil {
		t.Fatalf("NSE upstox + NSE bhavcopy: %+v", s)
	}

	// NSE unknown at Upstox -> BSE key; BSE bhavcopy fills.
	f = &fakeDaily{err: map[string]error{"NSE_EQ|" + isin: errors.New("upstox http 400")},
		data: map[string][]upstox.Candle{"BSE_EQ|" + isin: {candle("2026-12-09", 205)}}}
	s, _ = StockBars(ctx, ev, f, isin, "BSE", "", "500001", "2026-11-01", "2026-12-10")
	if s.Src != "BSE" || s.Upstox != 1 || s.Bhav != 1 || len(f.calls) != 2 {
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

	f := &fakeDaily{data: map[string][]upstox.Candle{upstox.Nifty50: {candle("2026-12-08", 24000), candle("2026-12-05", 23900)}}}
	s, err := IndexBars(ctx, ev, f, "Nifty 50", "2026-11-01", "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if s.Upstox != 2 || s.Bhav != 1 || len(s.Bars) != 3 || s.Src != "IDX" || len(s.Mismatch) != 0 {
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
