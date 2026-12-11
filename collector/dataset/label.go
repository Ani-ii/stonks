package dataset

import (
	"context"
	"log"
	"math"
	"reflect"
	"strings"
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
	OfficialClose(ctx context.Context, src, isin, day string) (float64, error)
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
	if len(stock) > 0 && auctionMissing(stock) {
		src, keyISIN, _ := strings.Cut(q.Key, "|")
		off, err := l.S.OfficialClose(ctx, strings.TrimSuffix(src, "_EQ"), keyISIN, day)
		if err != nil {
			l.Log.Printf("dataset #%d: official close: %v (will retry)", p.SignalID, err)
			return lab, false, true
		}
		if off <= 0 && !old {
			return lab, false, true // the price file may still come
		}
		if !setAuction(stock, off) {
			l.Log.Printf("dataset #%d: %s %s has no auction price and no usable official close (%.2f): last trade used", p.SignalID, q.Key, day, off)
		}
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

// auctionMin: since 7 Dec 2026 the close of F&O stocks is set in an auction from 15:30 to 15:40 (D-114). Upstox
// gives only those stocks candles from 15:30 on.
const auctionMin = 15*60 + 30

func inAuction(c upstox.Candle) bool {
	t := c.T.In(IST)
	return t.Hour()*60+t.Minute() >= auctionMin
}

// auctionMissing reports that the stock has auction candles but none with a trade (all stocks checked on 8 Dec 2026).
func auctionMissing(day []upstox.Candle) bool {
	found := false
	for _, c := range day {
		if inAuction(c) {
			found = true
			if c.Volume > 0 {
				return false
			}
		}
	}
	return found
}

// maxAuctionGapPct: an official close further than this from the last candle is on another price scale
// (Upstox rescales history after a bonus or split, the price file does not), so it is not used.
const maxAuctionGapPct = 5

// setAuction writes the official close into the day's last candle, where the auction price belongs.
func setAuction(day []upstox.Candle, official float64) bool {
	c := &day[len(day)-1]
	if official <= 0 || c.Close <= 0 || math.Abs(official/c.Close-1)*100 > maxAuctionGapPct {
		return false
	}
	c.Open, c.High, c.Low, c.Close = official, official, official, official
	return true
}

// Relabel computes the labels of one past session again and saves those that changed. A row that cannot be
// labelled now, or whose prices were rescaled since, keeps its label. Returns how many changed and how many were left.
func (l *Labeller) Relabel(ctx context.Context, rows []store.MLLabelled) (changed, skipped int, err error) {
	idx := map[string][]upstox.Candle{}
	for _, r := range rows {
		lab, ok, called := l.label(ctx, r.Row, idx)
		if ctx.Err() != nil {
			return changed, skipped, ctx.Err()
		}
		if called {
			time.Sleep(l.Pause)
		}
		if !ok || lab.Status != store.LabelOK || lab.SessionDay != r.Label.SessionDay || (lab.NiftyPct == nil && r.Label.NiftyPct != nil) {
			skipped++
			l.Log.Printf("relabel #%d: left as it was (now %q on %q)", r.Row.SignalID, lab.Status, lab.SessionDay)
			continue
		}
		if math.Abs(lab.Entry/r.Label.Entry-1)*100 > 0.5 { // a bonus or split since: same returns, other price scale
			skipped++
			l.Log.Printf("relabel #%d: left as it was (entry %.2f, now %.2f: prices rescaled)", r.Row.SignalID, r.Label.Entry, lab.Entry)
			continue
		}
		if reflect.DeepEqual(lab, r.Label) {
			continue
		}
		if err := l.S.SaveLabel(ctx, r.Row.SignalID, lab, l.Now()); err != nil {
			return changed, skipped, err
		}
		changed++
		o := r.Label
		l.Log.Printf("relabel #%d: entry %.2f -> %.2f, long %s %.4f -> %s %.4f, short %s %.4f -> %s %.4f, close %.4f -> %.4f", r.Row.SignalID,
			o.Entry, lab.Entry, o.LongExit, o.LongPct, lab.LongExit, lab.LongPct, o.ShortExit, o.ShortPct, lab.ShortExit, lab.ShortPct, o.ClosePct, lab.ClosePct)
	}
	return changed, skipped, nil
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
