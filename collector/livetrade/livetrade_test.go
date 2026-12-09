package livetrade

import (
	"bytes"
	"context"
	"log"
	"math"
	"strings"
	"testing"
	"time"

	"stonks/announce"
	"stonks/evaluator"
	"stonks/notify"
	"stonks/store"
	"stonks/upstox"
)

var day = time.Date(2026, 12, 8, 0, 0, 0, 0, IST) // Tuesday

func at(h, m int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

// bars: 5-min candles from 11:00, each [high, low, close].
func bars(v ...[3]float64) []upstox.Candle {
	var out []upstox.Candle
	for i, b := range v {
		out = append(out, upstox.Candle{T: at(11, 5*i), Open: b[2], High: b[0], Low: b[1], Close: b[2]})
	}
	return out
}

func TestSettle(t *testing.T) {
	cfg := evaluator.DefaultConfig() // target 2.5, stop 1.5, cost 0.3
	entry := 100.0
	cases := []struct {
		name, dir string
		c         []upstox.Candle
		reason    string
		exit, pct float64
	}{
		{"entry bar ignored, then target", "up", bars([3]float64{90, 90, 90}, [3]float64{101, 99.9, 100.5}, [3]float64{102.6, 100, 102}), "target", 102.5, 2.2},
		{"stop", "up", bars([3]float64{100, 100, 100}, [3]float64{100.2, 98.4, 99}), "stop", 98.5, -1.8},
		{"both in one bar = stop", "up", bars([3]float64{100, 100, 100}, [3]float64{103, 98, 100}), "ambiguous", 98.5, -1.8},
		{"close", "up", bars([3]float64{100, 100, 100}, [3]float64{101, 99.5, 101}), "close", 101, 0.7},
		{"short target", "down", bars([3]float64{100, 100, 100}, [3]float64{100.5, 97.4, 98}), "target", 97.5, 2.2},
		{"short stop", "down", bars([3]float64{100, 100, 100}, [3]float64{101.6, 99, 101}), "stop", 101.5, -1.8},
		{"nothing after entry", "up", bars([3]float64{100, 100, 100}), "no_data", 0, 0},
	}
	for _, c := range cases {
		r := Settle(c.c, at(11, 2), entry, c.dir, cfg) // entry inside the 11:00 bar
		if r.Reason != c.reason || math.Abs(r.Exit-c.exit) > 1e-9 || math.Abs(r.Pct-c.pct) > 1e-9 {
			t.Errorf("%s: got %v, want %s %.2f %.2f", c.name, r, c.reason, c.exit, c.pct)
		}
	}
}

type fakeStore struct {
	opened  []store.LiveTrade
	settled map[int64]string
}

func (f *fakeStore) ISINFor(_ context.Context, isin, sym, scrip string) (string, error) {
	if scrip == "500000" {
		return "INE000X01011", nil
	}
	return isin, nil
}
func (f *fakeStore) OpenLiveTrade(_ context.Context, t store.LiveTrade) error {
	f.opened = append(f.opened, t)
	return nil
}
func (f *fakeStore) UnsettledLiveTrades(context.Context) ([]store.LiveTrade, error) {
	var out []store.LiveTrade
	for _, t := range f.opened {
		if _, done := f.settled[t.SignalID]; !done {
			t.Company, t.Source = "Test Ltd", "BSE" // the real store joins these in
			out = append(out, t)
		}
	}
	return out, nil
}
func (f *fakeStore) SettleLiveTrade(_ context.Context, id int64, _ float64, _ int64, reason string, _ float64, _ int64, _ time.Time) error {
	f.settled[id] = reason
	return nil
}

type fakeMarket struct {
	q       upstox.Quote
	candles []upstox.Candle
}

func (m *fakeMarket) QuoteISIN(context.Context, string) (upstox.Quote, error) { return m.q, nil }
func (m *fakeMarket) Intraday(context.Context, string, int) ([]upstox.Candle, error) {
	return m.candles, nil
}
func (m *fakeMarket) Minutes(context.Context, string, int, string, string) ([]upstox.Candle, error) {
	return m.candles, nil
}

type fakeChats struct {
	buf   bytes.Buffer
	alert notify.Ref
}

func (c *fakeChats) Trade(ctx context.Context, text string, alert notify.Ref) (int64, string, bool, error) {
	c.alert = alert
	id, err := notify.Printer{W: &c.buf}.Send(ctx, text)
	return id + 7, "trades", true, err
}
func (c *fakeChats) ForChat(string) (notify.Sender, bool) { return notify.Printer{W: &c.buf}, true }

func TestTraderOpenAndSettle(t *testing.T) {
	now := at(11, 2)
	st := &fakeStore{settled: map[int64]string{}}
	mk := &fakeMarket{q: upstox.Quote{Key: "NSE_EQ|INE000X01011", Last: 100, PrevClose: 98, TradeTime: now.Add(-20 * time.Second)}}
	ch := &fakeChats{}
	tr := &Trader{S: st, M: mk, N: ch, Cfg: evaluator.DefaultConfig(), Now: func() time.Time { return now }, Log: log.New(&ch.buf, "", 0)}
	a := announce.Announcement{Company: "Test Ltd", Source: "BSE", ScripCode: "500000"}

	tr.Open(context.Background(), 1, a, "up", notify.Ref{ChatID: "up", MessageID: 41})
	if len(st.opened) != 1 || st.opened[0].EntryPrice != 100 || st.opened[0].MessageID != 7 || st.opened[0].ChatID != "trades" {
		t.Fatalf("opened %+v", st.opened)
	}
	if ch.alert != (notify.Ref{ChatID: "up", MessageID: 41}) {
		t.Errorf("live trade replied to %+v, want its alert", ch.alert)
	}
	if !strings.Contains(ch.buf.String(), "⚡ LIVE PAPER TRADE · BUY Test Ltd (BSE)") || !strings.Contains(ch.buf.String(), "Entry Rs 100.00 at 11:02") {
		t.Errorf("entry text:\n%s", ch.buf.String())
	}
	tr.Open(context.Background(), 2, a, "neutral", notify.Ref{})
	mk.q.TradeTime = now.Add(-30 * time.Minute) // stale quote: no entry
	tr.Open(context.Background(), 3, a, "up", notify.Ref{})
	now = at(15, 20) // too late to enter
	mk.q.TradeTime = now
	tr.Open(context.Background(), 4, a, "up", notify.Ref{})
	if len(st.opened) != 1 {
		t.Fatalf("only signal 1 should trade, got %d", len(st.opened))
	}

	mk.candles = bars([3]float64{100, 100, 100}, [3]float64{101, 99.5, 101})
	tr.SettleDue(context.Background()) // 15:20: market still open
	if len(st.settled) != 0 {
		t.Fatal("settled before the close")
	}
	now = at(15, 40)
	tr.SettleDue(context.Background())
	if st.settled[1] != "close" || !strings.Contains(ch.buf.String(), "✅ WIN · ⚡ BUY Test Ltd (BSE)") {
		t.Errorf("settled=%v\n%s", st.settled, ch.buf.String())
	}
}

type fakeHistory struct {
	q     upstox.Quote
	daily []upstox.Candle
	asked [2]string // from, to of the last Daily call
}

func (h *fakeHistory) QuoteISIN(context.Context, string) (upstox.Quote, error) { return h.q, nil }
func (h *fakeHistory) Daily(_ context.Context, _, from, to string) ([]upstox.Candle, error) {
	h.asked = [2]string{from, to}
	return h.daily, nil
}

func TestEntryDay(t *testing.T) {
	for filed, want := range map[time.Time]string{
		at(8, 0):   "2026-12-08", // pre-open: same day
		at(9, 15):  "2026-12-09", // market hours: next day (no next-open trade then, but stay defined)
		at(18, 30): "2026-12-09", // after close
	} {
		if got := EntryDay(filed).Format("2006-01-02"); got != want {
			t.Errorf("EntryDay(%v) = %s, want %s", filed, got, want)
		}
	}
}

// Entry price of a next-open trade (/open): the first session's open once it exists, else the latest price
// as an estimate.
func TestNextOpen(t *testing.T) {
	ctx := context.Background()
	filed := at(18, 30) // Tue 8 Dec evening: enters Wed 9 Dec
	wed := day.AddDate(0, 0, 1)
	h := &fakeHistory{q: upstox.Quote{Key: "NSE_EQ|X", Last: 105, Open: 103, TradeTime: at(15, 29)}}

	// Same evening: Tuesday's quote is not the entry.
	if p, exact, _ := NextOpen(ctx, h, "X", filed, at(20, 0)); p != 105 || exact {
		t.Errorf("before entry day: %v %v, want estimate 105", p, exact)
	}
	// Wednesday 08:00, market not open: quote still from Tuesday.
	if p, exact, _ := NextOpen(ctx, h, "X", filed, wed.Add(8*time.Hour)); p != 105 || exact {
		t.Errorf("entry day before open: %v %v", p, exact)
	}
	// Wednesday 10:00: today's open is the entry.
	h.q.TradeTime = wed.Add(10 * time.Hour)
	if p, exact, _ := NextOpen(ctx, h, "X", filed, wed.Add(10*time.Hour)); p != 103 || !exact {
		t.Errorf("entry day open: %v %v, want exact 103", p, exact)
	}
	// Thursday: Wednesday's daily candle has the open.
	thu := wed.AddDate(0, 0, 1)
	h.q.TradeTime, h.daily = thu.Add(10*time.Hour), []upstox.Candle{{T: wed, Open: 101}}
	if p, exact, _ := NextOpen(ctx, h, "X", filed, thu.Add(10*time.Hour)); p != 101 || !exact || h.asked != [2]string{"2026-12-09", "2026-12-09"} {
		t.Errorf("past session: %v %v asked %v", p, exact, h.asked)
	}
	// Thursday, Wednesday's candle not published yet: today's open would be wrong, so estimate.
	h.daily = nil
	if p, exact, _ := NextOpen(ctx, h, "X", filed, thu.Add(10*time.Hour)); p != 105 || exact {
		t.Errorf("past session missing: %v %v", p, exact)
	}
	// Filed Friday evening, asked Monday 10:00: only the weekend in between, so Monday's open is the entry.
	fri := day.AddDate(0, 0, 3).Add(18 * time.Hour)
	mon := day.AddDate(0, 0, 6)
	h.q.TradeTime = mon.Add(10 * time.Hour)
	if p, exact, _ := NextOpen(ctx, h, "X", fri, mon.Add(10*time.Hour)); p != 103 || !exact {
		t.Errorf("after weekend: %v %v", p, exact)
	}
}
