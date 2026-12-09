package dataset

import (
	"context"
	"log"
	"time"

	"stonks/evaluator"
	"stonks/livetrade"
	"stonks/store"
	"stonks/upstox"
)

const dateFmt = "2006-01-02"

type LabelStore interface {
	PendingLabels(ctx context.Context, limit int) ([]store.MLPending, error)
	SaveLabel(ctx context.Context, signalID int64, l store.MLLabel, now time.Time) error
	ISINFor(ctx context.Context, isin, symbol, scrip string) (string, error)
}

type Market interface {
	QuoteISIN(ctx context.Context, isin string) (upstox.Quote, error)
	Minutes(ctx context.Context, key string, minutes int, from, to string) ([]upstox.Candle, error)
}

// Labeller labels rows from past sessions only (Upstox publishes a day's candles after it ends), so it
// never races the live trades and a holiday shows up as a day without Nifty candles.
type Labeller struct {
	S     LabelStore
	M     Market
	Cfg   evaluator.Config
	Now   func() time.Time
	Log   *log.Logger
	Pause time.Duration // between rows that called Upstox (default 300 ms)

	// GiveUp is how long after the entry time a row may stay unlabelled before it is closed as no_data or
	// no_upstox (default 5 days: Upstox publishes past days late, U-36).
	GiveUp time.Duration
}

// Start is when a trade on this signal could have entered: at the signal time when it came in market
// hours before 15:15 IST (as a live trade, D-101), else at 09:15 of the next possible session (D-104).
func Start(created time.Time) time.Time {
	c := created.In(IST)
	m := c.Hour()*60 + c.Minute()
	if wd := c.Weekday(); wd != time.Saturday && wd != time.Sunday && m >= 9*60+15 && m < 15*60+15 {
		return c
	}
	d := livetrade.EntryDay(c)
	return time.Date(d.Year(), d.Month(), d.Day(), 9, 15, 0, 0, IST)
}

// Run labels up to limit pending rows and returns how many got a final label.
func (l *Labeller) Run(ctx context.Context, limit int) int {
	pending, err := l.S.PendingLabels(ctx, limit)
	if err != nil {
		l.Log.Printf("ERROR dataset: pending labels: %v", err)
		return 0
	}
	pause := l.Pause
	if pause <= 0 {
		pause = 300 * time.Millisecond
	}
	idx := map[string][]upstox.Candle{} // index candles per day range, for this pass
	done := 0
	for _, p := range pending {
		if ctx.Err() != nil {
			break
		}
		lab, ok, called := l.label(ctx, p, idx)
		if ok {
			if err := l.S.SaveLabel(ctx, p.SignalID, lab, l.Now()); err != nil {
				l.Log.Printf("ERROR dataset: saving label for #%d: %v", p.SignalID, err)
				return done
			}
			done++
		}
		if called {
			select {
			case <-ctx.Done():
			case <-time.After(pause):
			}
		}
	}
	return done
}

// label returns the final label (ok) or ok=false to try again on a later pass. called reports whether
// Upstox was asked anything.
func (l *Labeller) label(ctx context.Context, p store.MLPending, idxCache map[string][]upstox.Candle) (lab store.MLLabel, ok, called bool) {
	giveUp := l.GiveUp
	if giveUp <= 0 {
		giveUp = 5 * 24 * time.Hour
	}
	now := l.Now().In(IST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, IST)
	start := Start(time.UnixMilli(p.CreatedMs))
	if !start.Before(today) {
		return lab, false, false // its session is today or later
	}
	old := now.Sub(start) >= giveUp

	isin, err := l.S.ISINFor(ctx, p.ISIN, p.Symbol, p.Scrip)
	if err != nil {
		l.Log.Printf("dataset #%d: ISIN: %v", p.SignalID, err)
		return lab, false, false
	}
	if isin == "" {
		return store.MLLabel{Status: store.LabelNoUpstox}, true, false
	}
	q, err := l.M.QuoteISIN(ctx, isin)
	if err != nil || q.Key == "" {
		if old {
			return store.MLLabel{Status: store.LabelNoUpstox}, true, true
		}
		return lab, false, true
	}
	lab.InstrumentKey = q.Key

	from := start.Format(dateFmt)
	last := start.AddDate(0, 0, 6)
	if y := today.AddDate(0, 0, -1); last.After(y) {
		last = y
	}
	rangeKey := from + "/" + last.Format(dateFmt)
	idx, cached := idxCache[rangeKey]
	if !cached {
		idx, err = l.M.Minutes(ctx, livetrade.IndexKey, 5, from, last.Format(dateFmt))
		if err != nil {
			l.Log.Printf("dataset #%d: index candles: %v (will retry)", p.SignalID, err)
			return lab, false, true
		}
		idxCache[rangeKey] = idx
	}
	if len(idx) == 0 {
		if old {
			lab.Status = store.LabelNoData
			return lab, true, true
		}
		return lab, false, true // not published yet, or only holidays so far
	}
	day := idx[0].T.In(IST).Format(dateFmt)
	// A weekday before the first index day is a holiday or a day Upstox has not published yet: only time
	// tells them apart.
	for d := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, IST); d.Format(dateFmt) < day; d = d.AddDate(0, 0, 1) {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday && !old {
			return lab, false, true
		}
	}
	lab.SessionDay = day

	candles, err := l.M.Minutes(ctx, q.Key, 5, day, day)
	if err != nil {
		l.Log.Printf("dataset #%d: candles: %v (will retry)", p.SignalID, err)
		return lab, false, true
	}
	stock := onDay(candles, day)
	from0 := start
	if day != start.Format(dateFmt) {
		from0 = time.Time{} // a later session: enter at its open
	}
	var entry *upstox.Candle
	for i := range stock {
		if !stock[i].T.Before(from0) {
			entry = &stock[i]
			break
		}
	}
	if entry == nil || entry.Open <= 0 {
		if len(stock) == 0 && !old {
			return lab, false, true // the stock's day may be published after the index's: decide after GiveUp
		}
		lab.Status = store.LabelNotTraded
		return lab, true, true
	}
	long := livetrade.Settle(stock, entry.T, entry.Open, "up", l.Cfg)
	short := livetrade.Settle(stock, entry.T, entry.Open, "down", l.Cfg)
	end := stock[len(stock)-1]
	lab.Status = store.LabelOK
	lab.Entry, lab.EntryMs = entry.Open, entry.T.UnixMilli()
	lab.LongExit, lab.LongPct = long.Reason, round(long.Pct)
	lab.ShortExit, lab.ShortPct = short.Reason, round(short.Pct)
	lab.ClosePct = round((end.Close/entry.Open - 1) * 100)
	lab.NiftyPct = niftyMove(onDay(idx, day), entry.T)
	return lab, true, true
}

// niftyMove is the index move from the open of the candle at or after t to the session's last close.
func niftyMove(idx []upstox.Candle, t time.Time) *float64 {
	for i, c := range idx {
		if !c.T.Before(t) && c.Open > 0 {
			v := round((idx[len(idx)-1].Close/idx[i].Open - 1) * 100)
			return &v
		}
	}
	return nil
}

func onDay(candles []upstox.Candle, day string) []upstox.Candle {
	var out []upstox.Candle
	for _, c := range candles {
		if c.T.In(IST).Format(dateFmt) == day {
			out = append(out, c)
		}
	}
	return out
}
