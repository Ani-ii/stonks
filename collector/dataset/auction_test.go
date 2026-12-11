package dataset

import (
	"bytes"
	"context"
	"log"
	"math"
	"testing"
	"time"

	"stonks/evaluator"
	"stonks/livetrade"
	"stonks/store"
	"stonks/upstox"
)

// withAuction adds the 15:30 and 15:35 candles Upstox gives for F&O stocks since 7 Dec 2026: the first has no
// volume; the second holds the auction price, or repeats the last trade with volume 0 when Upstox lacks it.
func withAuction(day time.Time, c []upstox.Candle, price float64, volume int64) []upstox.Candle {
	last := c[len(c)-1].Close
	if volume == 0 {
		price = last
	}
	at := func(min int) time.Time { return time.Date(day.Year(), day.Month(), day.Day(), 15, min, 0, 0, IST) }
	return append(c, upstox.Candle{T: at(30), Open: last, High: last, Low: last, Close: last},
		upstox.Candle{T: at(35), Open: price, High: price, Low: price, Close: price, Volume: volume})
}

// D-114: a missing auction price is replaced by the official close of the price file.
func TestLabelClosingAuction(t *testing.T) {
	ctx := context.Background()
	tue := ist(2026, 12, 8, 0, 0)
	stock := func() []upstox.Candle { return session(tue, flat(100)) }
	mk := &fakeMarket{byKey: map[string][]upstox.Candle{
		livetrade.IndexKey: withAuction(tue, session(tue, flat(1000)), 1000, 0), // the index never has volume
		"NSE_EQ|HAS":       withAuction(tue, stock(), 101, 500),
		"NSE_EQ|MISS":      withAuction(tue, stock(), 0, 0),
		"NSE_EQ|WAIT":      withAuction(tue, stock(), 0, 0),
		"NSE_EQ|SPLIT":     withAuction(tue, stock(), 0, 0),
		"NSE_EQ|NOFNO":     stock(),
	}}
	day := "|2026-12-08"
	st := &fakeStore{labels: map[int64]store.MLLabel{}, closes: map[string]float64{
		"NSE|HAS" + day: 103, "NSE|MISS" + day: 102, "BSE|WAIT" + day: 102, "NSE|SPLIT" + day: 200, "NSE|NOFNO" + day: 99}}
	for i, isin := range []string{"HAS", "MISS", "WAIT", "SPLIT", "NOFNO"} {
		st.pending = append(st.pending, store.MLPending{SignalID: int64(i + 1), ISIN: isin, CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()})
	}
	var logs bytes.Buffer
	now := ist(2026, 12, 9, 10, 0)
	l := &Labeller{S: st, M: mk, Cfg: evaluator.DefaultConfig(), Now: func() time.Time { return now }, Log: log.New(&logs, "", 0), Pause: time.Millisecond}
	l.Run(ctx, 100)

	check := func(id int64, name string, want float64) {
		t.Helper()
		got, ok := st.labels[id]
		if !ok || got.Status != store.LabelOK || math.Abs(got.ClosePct-want) > 1e-9 || got.LongExit != "close" ||
			math.Abs(got.LongPct-(want-0.3)) > 1e-9 || math.Abs(got.ShortPct-(-want-0.3)) > 1e-9 && got.ShortExit == "close" {
			t.Errorf("%s: %+v, want a close move of %v%%", name, got, want)
		}
	}
	check(1, "auction price in the candles wins over the file", 1)
	check(2, "auction price missing: official close", 2)
	if _, ok := st.labels[3]; ok {
		t.Error("price file of that exchange not stored yet: must wait")
	}
	check(4, "official close on another scale (split): last trade", 0)
	check(5, "not an F&O stock: last trade, not the official average", 0)

	now = ist(2026, 12, 15, 10, 0) // after the give-up time the last trade is used
	l.Run(ctx, 100)
	check(3, "price file never came", 0)
}

func TestRelabel(t *testing.T) {
	ctx := context.Background()
	tue := ist(2026, 12, 8, 0, 0)
	mk := &fakeMarket{byKey: map[string][]upstox.Candle{
		livetrade.IndexKey: withAuction(tue, session(tue, flat(1000)), 1000, 0),
		"NSE_EQ|MISS":      withAuction(tue, session(tue, flat(100)), 0, 0),
		"NSE_EQ|SAME":      session(tue, flat(100)),
		"NSE_EQ|SPLIT":     session(tue, flat(20)),
	}}
	st := &fakeStore{labels: map[int64]store.MLLabel{}, closes: map[string]float64{"NSE|MISS|2026-12-08": 102}}
	var logs bytes.Buffer
	l := &Labeller{S: st, M: mk, Cfg: evaluator.DefaultConfig(), Now: func() time.Time { return ist(2026, 12, 11, 19, 0) }, Log: log.New(&logs, "", 0)}
	row := func(id int64, isin string) store.MLLabelled {
		return store.MLLabelled{Row: store.MLPending{SignalID: id, ISIN: isin, CreatedMs: ist(2026, 12, 7, 18, 0).UnixMilli()},
			Label: store.MLLabel{Status: store.LabelOK, InstrumentKey: "NSE_EQ|" + isin, SessionDay: "2026-12-08", Entry: 100,
				EntryMs: ist(2026, 12, 8, 9, 15).UnixMilli(), LongExit: "close", LongPct: -0.3, ShortExit: "close", ShortPct: -0.3, NiftyPct: fp(0)}}
	}
	rows := []store.MLLabelled{row(1, "MISS"), row(2, "SAME"), row(3, "GONE"), row(4, "SPLIT")} // GONE: no candles now; SPLIT: rescaled 1:5 since
	changed, skipped, err := l.Relabel(ctx, rows)
	if err != nil || changed != 1 || skipped != 2 || len(st.labels) != 1 {
		t.Fatalf("changed %d skipped %d err %v saved %+v\n%s", changed, skipped, err, st.labels, logs.String())
	}
	if g := st.labels[1]; g.ClosePct != 2 || g.LongPct != 1.7 {
		t.Errorf("relabelled %+v", g)
	}
	rows[0].Label = st.labels[1]
	if changed, _, _ = l.Relabel(ctx, rows); changed != 0 {
		t.Error("a second run must change nothing")
	}
}
