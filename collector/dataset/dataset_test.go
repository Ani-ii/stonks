package dataset

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"strings"
	"testing"
	"time"

	"stonks/analyzer"
	"stonks/announce"
	"stonks/evaluator"
	"stonks/livetrade"
	"stonks/store"
	"stonks/upstox"
)

func ist(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, IST) }

func fp(v float64) *float64 { return &v }

func TestBuild(t *testing.T) {
	filed := ist(2026, 12, 8, 18, 0) // Tuesday after the close
	row := store.Row{A: announce.Announcement{Source: "BSE", Category: "Result", DisseminatedAt: filed}, FirstSeen: filed.Add(40 * time.Second)}
	sig := analyzer.Signal{Model: "m", Direction: "up", Confidence: 0.8, Materiality: "high", Flags: "mixed_profit_revenue",
		Extraction: &analyzer.Extraction{IsResults: true,
			NetProfit: analyzer.Figures{Current: fp(120), YearAgo: fp(100), Previous: fp(-40)},
			Revenue:   analyzer.Figures{Current: fp(90), YearAgo: fp(100)}}}
	var bars []evaluator.Bar
	for i := 0; i < 25; i++ {
		d := ist(2026, 11, 1, 0, 0).AddDate(0, 0, i).Format("2006-01-02")
		bars = append(bars, evaluator.Bar{Date: d, Open: 100, High: 101 + float64(i), Low: 99, Close: 100 + float64(i), Volume: 10})
	}
	f := Build(Input{Row: row, Sig: sig, TextChars: 5000, Created: filed.Add(2 * time.Minute), Gate: true, Bars: bars,
		Quote: &upstox.Quote{Last: 110, PrevClose: 100, TradeTime: ist(2026, 12, 8, 15, 29)}})
	if f.Session != "after_close" || f.FiledMinute != 18*60 || f.Weekday != 2 || *f.SeenAfterS != 40 || f.SignalAfterS != 120 || !f.AlertGate {
		t.Errorf("timing %+v", f)
	}
	if !f.IsResults || *f.ProfitYoYPct != 20 || *f.ProfitQoQPct != 400 || *f.RevenueYoYPct != -10 || f.RevenueQoQPct != nil {
		t.Errorf("growth %+v", f)
	}
	if f.PreAsOf != "2026-11-25" || f.Pre1DPct == nil || f.Pre20DPct == nil || f.PreVol20DPct == nil {
		t.Errorf("pre-move %+v", f)
	}
	if f.TodayPct == nil || math.Abs(*f.TodayPct-10) > 1e-9 {
		t.Errorf("today %v", f.TodayPct)
	}

	// No prices, a quote from another day, a backlog row: all unknown, not zero.
	row.Backlog = true
	g := Build(Input{Row: row, Sig: analyzer.Signal{Direction: "neutral"}, Created: filed,
		Quote: &upstox.Quote{Last: 110, PrevClose: 100, TradeTime: ist(2026, 12, 7, 15, 29)}})
	b, _ := json.Marshal(g)
	for _, k := range []string{`"pre_1d_pct":null`, `"today_pct":null`, `"seen_after_s":null`, `"profit_yoy_pct":null`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("want %s in %s", k, b)
		}
	}
	if cols := Columns(); cols[0] != "v" || !strings.Contains(strings.Join(cols, ","), "pre_from_20d_high_pct") {
		t.Errorf("columns %v", cols)
	}
	for in, want := range map[time.Time]string{ist(2026, 12, 8, 9, 14): "pre_open", ist(2026, 12, 8, 9, 15): "market_hours",
		ist(2026, 12, 8, 15, 30): "after_close", ist(2026, 12, 12, 11, 0): "weekend"} {
		if got := Session(in); got != want {
			t.Errorf("Session(%v) = %s, want %s", in, got, want)
		}
	}
}

func TestBackfill(t *testing.T) {
	var saved []string
	s := &Snapshotter{Save: func(_ context.Context, id int64, v int, js string, bf bool, _ time.Time) error {
		if !bf || v != FeatureVersion {
			t.Errorf("backfill flags %v %d", bf, v)
		}
		saved = append(saved, js)
		return nil
	}, Quote: func(context.Context, announce.Announcement) (upstox.Quote, error) {
		t.Error("backfill must not ask for a live quote")
		return upstox.Quote{}, nil
	}}
	n, err := s.Backfill(context.Background(), []store.Unsnapshotted{{SignalID: 3, Direction: "up", Alerted: true,
		ExtractionJSON: `{"is_results":true,"net_profit":{"current":2,"year_ago":1}}`,
		Row:            store.Row{A: announce.Announcement{DisseminatedAt: ist(2026, 12, 8, 18, 0)}}, CreatedMs: ist(2026, 12, 8, 18, 1).UnixMilli()}})
	if err != nil || n != 1 || !strings.Contains(saved[0], `"profit_yoy_pct":100`) || !strings.Contains(saved[0], `"backfilled":true`) ||
		!strings.Contains(saved[0], `"alert_gate":true`) {
		t.Fatalf("backfill %d %v %v", n, err, saved)
	}
}

func TestStart(t *testing.T) {
	for in, want := range map[time.Time]time.Time{
		ist(2026, 12, 8, 11, 2):  ist(2026, 12, 8, 11, 2), // market hours: right away
		ist(2026, 12, 8, 8, 30):  ist(2026, 12, 8, 9, 15), // pre-open: that day's open
		ist(2026, 12, 8, 15, 20): ist(2026, 12, 9, 9, 15), // too late in the session
		ist(2026, 12, 8, 18, 0):  ist(2026, 12, 9, 9, 15),
		ist(2026, 12, 12, 11, 0): ist(2026, 12, 13, 9, 15), // Saturday: Sunday, the index decides the session
	} {
		if got := Start(in); !got.Equal(want) {
			t.Errorf("Start(%v) = %v, want %v", in, got, want)
		}
	}
}

// ---- labeller fakes ----

type fakeStore struct {
	pending []store.MLPending
	labels  map[int64]store.MLLabel
	closes  map[string]float64 // official close by "src|isin|day"
}

func (f *fakeStore) PendingLabels(context.Context, int) ([]store.MLPending, error) {
	var out []store.MLPending
	for _, p := range f.pending {
		if _, done := f.labels[p.SignalID]; !done {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *fakeStore) SaveLabel(_ context.Context, id int64, l store.MLLabel, _ time.Time) error {
	f.labels[id] = l
	return nil
}
func (f *fakeStore) ISINFor(_ context.Context, isin, _, _ string) (string, error) { return isin, nil }

func (f *fakeStore) OfficialClose(_ context.Context, src, isin, day string) (float64, error) {
	return f.closes[src+"|"+isin+"|"+day], nil
}

type fakeMarket struct{ byKey map[string][]upstox.Candle }

func (m *fakeMarket) QuoteISIN(_ context.Context, isin string) (upstox.Quote, error) {
	if isin == "BAD" {
		return upstox.Quote{}, errors.New("not found")
	}
	return upstox.Quote{Key: "NSE_EQ|" + isin}, nil
}
func (m *fakeMarket) Minutes(_ context.Context, key string, _ int, from, to string) ([]upstox.Candle, error) {
	var out []upstox.Candle
	for _, c := range m.byKey[key] {
		if d := c.T.In(IST).Format(dateFmt); d >= from && d <= to {
			out = append(out, c)
		}
	}
	return out, nil
}

// session makes 75 five-minute candles 09:15-15:25 of one day; px gives [open, high, low, close] of candle i.
func session(day time.Time, px func(i int) [4]float64) []upstox.Candle {
	var out []upstox.Candle
	for i := 0; i < 75; i++ {
		p := px(i)
		out = append(out, upstox.Candle{T: time.Date(day.Year(), day.Month(), day.Day(), 9, 15, 0, 0, IST).Add(time.Duration(5*i) * time.Minute),
			Open: p[0], High: p[1], Low: p[2], Close: p[3]})
	}
	return out
}

func flat(v float64) func(int) [4]float64 {
	return func(int) [4]float64 { return [4]float64{v, v, v, v} }
}

func TestLabeller(t *testing.T) {
	tue, thu := ist(2026, 12, 8, 0, 0), ist(2026, 12, 10, 0, 0)
	idx := append(session(tue, func(i int) [4]float64 { return [4]float64{1000, 1000, 1000, 1000 + float64(i)/7.4} }), // +1% by the close
		session(thu, flat(2000))...)
	// A: rises steadily; reaches +2.5% at candle 30 (long target), the short is stopped at +1.5% earlier.
	a := session(tue, func(i int) [4]float64 { p := 100 + float64(i)*0.1; return [4]float64{p, p + 0.1, p, p + 0.1} })
	// B: flat at 50 until 11:00, then 51 from the 11:05 candle on.
	b := session(tue, func(i int) [4]float64 {
		if i < 22 {
			return [4]float64{50, 50, 50, 50}
		}
		return [4]float64{51, 51, 51, 51}
	})
	mk := &fakeMarket{byKey: map[string][]upstox.Candle{livetrade.IndexKey: idx, "NSE_EQ|A": a, "NSE_EQ|B": b,
		"NSE_EQ|C": session(thu, flat(10))}}
	st := &fakeStore{labels: map[int64]store.MLLabel{}, pending: []store.MLPending{
		{SignalID: 1, ISIN: "A", CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()},   // Monday after close: Tuesday's open
		{SignalID: 2, ISIN: "B", CreatedMs: ist(2026, 12, 8, 11, 2).UnixMilli()},   // market hours: the 11:05 candle
		{SignalID: 3, ISIN: "C", CreatedMs: ist(2026, 12, 8, 18, 0).UnixMilli()},   // Wednesday is a holiday: Thursday
		{SignalID: 4, ISIN: "", CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()},    // no ISIN
		{SignalID: 5, ISIN: "D", CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()},   // no candles that day
		{SignalID: 6, ISIN: "A", CreatedMs: ist(2026, 12, 11, 8, 0).UnixMilli()},   // session is today
		{SignalID: 7, ISIN: "BAD", CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()}, // quote fails: retried, then given up
	}}
	var logs bytes.Buffer
	now := ist(2026, 12, 11, 16, 0) // Friday
	l := &Labeller{S: st, M: mk, Cfg: evaluator.DefaultConfig(), Now: func() time.Time { return now }, Log: log.New(&logs, "", 0), Pause: time.Millisecond}
	if n := l.Run(context.Background(), 100); n != 3 {
		t.Fatalf("labelled %d, want 3 (A, B, no ISIN; D waits); labels %+v", n, st.labels)
	}
	la := st.labels[1]
	if la.Status != store.LabelOK || la.SessionDay != "2026-12-08" || la.Entry != 100 || la.LongExit != "target" || la.ShortExit != "stop" ||
		math.Abs(la.LongPct-2.2) > 1e-9 || math.Abs(la.ShortPct+1.8) > 1e-9 || la.NiftyPct == nil || math.Abs(*la.NiftyPct-1) > 0.01 {
		t.Errorf("A %+v nifty %v", la, la.NiftyPct)
	}
	lb := st.labels[2]
	if lb.Entry != 51 || lb.EntryMs != ist(2026, 12, 8, 11, 5).UnixMilli() || lb.ClosePct != 0 || lb.LongExit != "close" {
		t.Errorf("B must enter at the 11:05 open: %+v", lb)
	}
	if st.labels[4].Status != store.LabelNoUpstox {
		t.Errorf("no ISIN %+v", st.labels[4])
	}
	if _, ok := st.labels[5]; ok {
		t.Errorf("D: index traded, stock has no candles: must wait while young (published late?), got %+v", st.labels[5])
	}
	if _, ok := st.labels[3]; ok {
		t.Errorf("holiday or unpublished Wednesday: must wait while young, got %+v", st.labels[3])
	}
	if _, ok := st.labels[6]; ok {
		t.Errorf("today's session must not be labelled yet")
	}
	if _, ok := st.labels[7]; ok {
		t.Errorf("a failed quote is retried while young")
	}

	// Past the give-up time: Wednesday is taken as a holiday, BAD and the unpublished Friday are given up.
	now = ist(2026, 12, 17, 16, 0)
	l.Run(context.Background(), 100)
	if lc := st.labels[3]; lc.Status != store.LabelOK || lc.SessionDay != "2026-12-10" || lc.Entry != 10 {
		t.Errorf("C %+v", lc)
	}
	if st.labels[5].Status != store.LabelNotTraded {
		t.Errorf("D after the give-up time: %+v", st.labels[5])
	}
	if st.labels[7].Status != store.LabelNoUpstox {
		t.Errorf("BAD %+v", st.labels[7])
	}
	if l6 := st.labels[6]; l6.Status != store.LabelNoData {
		t.Errorf("Friday has no index candles after 5+ days: %+v", l6)
	}
}
