// Package livetrade runs the paper trades on Upstox prices. Live trades (D-101), for alerts sent during
// market hours, enter at the Upstox live price when the alert goes out. Next-open trades (D-104), for alerts
// outside market hours, enter at the open of the next session. Both exit at the profit target, the
// stop-loss or that day's close, judged on 5-minute candles, and are settled soon after the close.
// Paper only: no order is ever placed (the Upstox token is read-only and cannot trade).
package livetrade

import (
	"context"
	"fmt"
	"log"
	"time"

	"stonks/announce"
	"stonks/evaluator"
	"stonks/notify"
	"stonks/report"
	"stonks/store"
	"stonks/upstox"
)

var IST = upstox.IST

// Latest entry time: later alerts leave too little of the session to judge (D-101).
const lastEntryMin = 15*60 + 15

// settleMin is when a session's trades are settled, in minutes after midnight IST. Since 7 Dec 2026 the close
// of F&O stocks comes from an auction that runs to 15:40; before 15:45 its price may not be in the candles (D-114).
const settleMin = 15*60 + 45

type Store interface {
	ISINFor(ctx context.Context, isin, symbol, scrip string) (string, error)
	OpenLiveTrade(ctx context.Context, t store.LiveTrade) error
	UnsettledLiveTrades(ctx context.Context) ([]store.LiveTrade, error)
	SettleLiveTrade(ctx context.Context, signalID int64, st store.Settlement, now time.Time) error
	SetEntryDay(ctx context.Context, signalID int64, day string) error
}

type Market interface {
	QuoteISIN(ctx context.Context, isin string) (upstox.Quote, error)
	Intraday(ctx context.Context, key string, minutes int) ([]upstox.Candle, error)
	Minutes(ctx context.Context, key string, minutes int, from, to string) ([]upstox.Candle, error)
}

// Chats is notify.Router.
type Chats interface {
	Trade(ctx context.Context, text string, alert notify.Ref) (id int64, chatID string, ok bool, err error)
	ForChat(chatID string) (notify.Sender, bool)
}

type Trader struct {
	S   Store
	M   Market
	N   Chats
	Cfg evaluator.Config
	Now func() time.Time
	Log *log.Logger
}

// Open posts a live entry for an UP/DOWN alert sent in market hours, if a fresh live price exists, as a
// reply to that alert.
func (t *Trader) Open(ctx context.Context, signalID int64, a announce.Announcement, direction string, alert notify.Ref) {
	if direction != "up" && direction != "down" {
		return
	}
	now := t.Now()
	if !evaluator.InMarketHours(now) || minutes(now) >= lastEntryMin {
		return
	}
	isin, err := t.S.ISINFor(ctx, a.ISIN, a.Symbol, a.ScripCode)
	if err != nil || isin == "" {
		t.Log.Printf("live trade #%d skipped: no ISIN (%v)", signalID, err)
		return
	}
	q, err := t.M.QuoteISIN(ctx, isin)
	if err != nil {
		t.Log.Printf("live trade #%d skipped: quote: %v", signalID, err)
		return
	}
	// A quote whose last trade is older than 10 minutes means the stock is not trading now (halted, circuit,
	// illiquid): no fair entry price.
	if q.TradeTime.IsZero() || now.Sub(q.TradeTime) > 10*time.Minute {
		t.Log.Printf("live trade #%d skipped: last trade %v is stale", signalID, q.TradeTime.In(IST).Format("02 Jan 15:04"))
		return
	}
	text := report.FormatLiveEntry(a.Company, a.Source, direction, q.Last, now, t.Cfg)
	id, chatID, ok, err := t.N.Trade(ctx, text, alert)
	if !ok {
		return
	}
	if err != nil {
		t.Log.Printf("ERROR sending live trade for #%d: %v", signalID, err)
		return
	}
	if err := t.S.OpenLiveTrade(ctx, store.LiveTrade{SignalID: signalID, Direction: direction, InstrumentKey: q.Key,
		EntryPrice: q.Last, EntryMs: now.UnixMilli(), ChatID: chatID, MessageID: id}); err != nil {
		t.Log.Printf("ERROR saving live trade for #%d: %v", signalID, err)
	}
}

// OpenNext posts the entry of a next-open paper trade (D-104) for an UP/DOWN alert sent outside market
// hours, as a reply to that alert, and records it for settlement on Upstox prices. ok is false when the
// stock cannot be found on Upstox (no ISIN, no quote) or no trades chat is configured; the caller may then
// use the end-of-day path (D-098).
func (t *Trader) OpenNext(ctx context.Context, signalID int64, a announce.Announcement, direction string, alert notify.Ref) (ok bool) {
	if direction != "up" && direction != "down" {
		return false
	}
	isin, err := t.S.ISINFor(ctx, a.ISIN, a.Symbol, a.ScripCode)
	if err != nil || isin == "" {
		t.Log.Printf("next-open trade #%d: no ISIN (%v)", signalID, err)
		return false
	}
	q, err := t.M.QuoteISIN(ctx, isin)
	if err != nil || q.Key == "" {
		t.Log.Printf("next-open trade #%d: quote: %v", signalID, err)
		return false
	}
	now := t.Now()
	// The entry is the open of a session that starts after both the filing and this message: a late alert
	// (runner behind) must not enter at an open that has already happened.
	day := EntryDay(a.DisseminatedAt)
	if d := EntryDay(now); d.After(day) {
		day = d
	}
	text := report.FormatTradeEntry(a.Company, a.Source, direction, a.DisseminatedAt, t.Cfg)
	id, chatID, sent, err := t.N.Trade(ctx, text, alert)
	if !sent {
		return false
	}
	if err != nil {
		t.Log.Printf("ERROR sending next-open trade for #%d: %v", signalID, err)
		return true // the alert went out; a failed send is not retried (as D-098)
	}
	if err := t.S.OpenLiveTrade(ctx, store.LiveTrade{SignalID: signalID, Kind: store.KindNextOpen, EntryDay: day.Format(dateFmt),
		Direction: direction, InstrumentKey: q.Key, EntryMs: now.UnixMilli(), ChatID: chatID, MessageID: id}); err != nil {
		t.Log.Printf("ERROR saving next-open trade for #%d: %v", signalID, err)
	}
	return true
}

const dateFmt = "2006-01-02"

// IndexKey is the Nifty 50 on Upstox: a weekday without index candles was an exchange holiday.
const IndexKey = upstox.Nifty50

// SettleDue judges every open trade whose session has closed and replies with the result under its entry.
func (t *Trader) SettleDue(ctx context.Context) {
	trades, err := t.S.UnsettledLiveTrades(ctx)
	if err != nil {
		t.Log.Printf("ERROR reading live trades: %v", err)
		return
	}
	now := t.Now()
	for _, lt := range trades {
		var st store.Settlement
		var exitAt time.Time
		var done bool
		if lt.Kind == store.KindNextOpen {
			st, exitAt, done = t.settleNextOpen(ctx, lt, now)
		} else {
			st, exitAt, done = t.settleLive(ctx, lt, now)
		}
		if !done {
			continue
		}
		entry := lt.EntryPrice
		if st.Entry > 0 {
			entry = st.Entry
		}
		text := report.FormatLiveResult(lt.Kind, lt.Company, lt.Source, lt.Direction, entry, st.Exit, exitAt, st.Reason, st.TradePct)
		var msgID int64
		if s, found := t.N.ForChat(lt.ChatID); found {
			msgID, err = s.Reply(ctx, text, lt.MessageID)
		} else {
			msgID, err = s.Send(ctx, text)
		}
		if err != nil {
			t.Log.Printf("ERROR sending trade result for #%d: %v", lt.SignalID, err)
			continue
		}
		st.ResultMsgID = msgID
		if err := t.S.SettleLiveTrade(ctx, lt.SignalID, st, now); err != nil {
			t.Log.Printf("ERROR saving trade result for #%d: %v", lt.SignalID, err)
		}
	}
}

// settleLive judges a live trade once its session has closed (D-101).
func (t *Trader) settleLive(ctx context.Context, lt store.LiveTrade, now time.Time) (store.Settlement, time.Time, bool) {
	entryAt := time.UnixMilli(lt.EntryMs).In(IST)
	day := entryAt.Format(dateFmt)
	closeAt := time.Date(entryAt.Year(), entryAt.Month(), entryAt.Day(), 0, settleMin, 0, 0, IST)
	if now.Before(closeAt) {
		return store.Settlement{}, time.Time{}, false
	}
	var candles []upstox.Candle
	var err error
	if now.In(IST).Format(dateFmt) == day {
		candles, err = t.M.Intraday(ctx, lt.InstrumentKey, 5)
	} else {
		candles, err = t.M.Minutes(ctx, lt.InstrumentKey, 5, day, day)
	}
	if err != nil {
		t.Log.Printf("live trade #%d: candles: %v (will retry)", lt.SignalID, err)
		return store.Settlement{}, time.Time{}, false
	}
	r := Settle(candles, entryAt, lt.EntryPrice, lt.Direction, t.Cfg)
	if r.Reason == "no_data" && now.Sub(closeAt) < 72*time.Hour {
		return store.Settlement{}, time.Time{}, false // Upstox may publish the past session later; give it three days
	}
	return r.settlement(), r.ExitAt, true
}

// settleNextOpen judges a next-open trade (D-104) after the close of its entry session: the first session
// from entry_day. Normally that is today, read from today's candles from 15:45. A weekday without Nifty
// candles was a holiday: entry_day moves on. If the runner missed the session (it was down), the past
// days are read once Upstox has published them (up to three days), else the trade ends as no_data.
func (t *Trader) settleNextOpen(ctx context.Context, lt store.LiveTrade, now time.Time) (store.Settlement, time.Time, bool) {
	first, err := time.ParseInLocation(dateFmt, lt.EntryDay, IST)
	if err != nil {
		t.Log.Printf("next-open trade #%d: bad entry day %q", lt.SignalID, lt.EntryDay)
		return store.Settlement{Reason: "no_data"}, time.Time{}, true
	}
	n := now.In(IST)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, IST)
	if first.After(today) {
		return store.Settlement{}, time.Time{}, false
	}
	missed := false
	for d := first; d.Before(today); d = d.AddDate(0, 0, 1) {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			missed = true
			break
		}
	}
	if missed {
		from, to := first.Format(dateFmt), today.AddDate(0, 0, -1).Format(dateFmt)
		idx, err := t.M.Minutes(ctx, IndexKey, 5, from, to)
		if err != nil {
			t.Log.Printf("next-open trade #%d: index candles: %v (will retry)", lt.SignalID, err)
			return store.Settlement{}, time.Time{}, false
		}
		if len(idx) == 0 {
			if now.Sub(first) < 4*24*time.Hour {
				return store.Settlement{}, time.Time{}, false // not published yet
			}
			return store.Settlement{Reason: "no_data"}, time.Time{}, true
		}
		day := idx[0].T.In(IST).Format(dateFmt)
		candles, err := t.M.Minutes(ctx, lt.InstrumentKey, 5, day, day)
		if err != nil {
			t.Log.Printf("next-open trade #%d: candles: %v (will retry)", lt.SignalID, err)
			return store.Settlement{}, time.Time{}, false
		}
		if len(onDay(candles, day)) == 0 && now.Sub(first) < 4*24*time.Hour {
			// The index day is published but the stock's may come later: not_traded only after the wait.
			return store.Settlement{}, time.Time{}, false
		}
		return t.judgeSession(lt, candles, day)
	}
	next := today.AddDate(0, 0, 1).Format(dateFmt)
	if wd := today.Weekday(); wd == time.Saturday || wd == time.Sunday {
		if err := t.S.SetEntryDay(ctx, lt.SignalID, next); err != nil {
			t.Log.Printf("ERROR moving next-open trade #%d to %s: %v", lt.SignalID, next, err)
		}
		return store.Settlement{}, time.Time{}, false
	}
	if n.Before(today.Add(settleMin * time.Minute)) {
		return store.Settlement{}, time.Time{}, false
	}
	day := today.Format(dateFmt)
	idx, err := t.M.Intraday(ctx, IndexKey, 5)
	if err != nil {
		t.Log.Printf("next-open trade #%d: index candles: %v (will retry)", lt.SignalID, err)
		return store.Settlement{}, time.Time{}, false
	}
	if len(onDay(idx, day)) == 0 {
		// No session today (exchange holiday): the entry is the next session.
		if err := t.S.SetEntryDay(ctx, lt.SignalID, next); err != nil {
			t.Log.Printf("ERROR moving next-open trade #%d to %s: %v", lt.SignalID, next, err)
		}
		return store.Settlement{}, time.Time{}, false
	}
	candles, err := t.M.Intraday(ctx, lt.InstrumentKey, 5)
	if err != nil {
		t.Log.Printf("next-open trade #%d: candles: %v (will retry)", lt.SignalID, err)
		return store.Settlement{}, time.Time{}, false
	}
	return t.judgeSession(lt, candles, day)
}

// judgeSession settles a next-open trade on the 5-minute candles of its entry session (day): entry at the
// first candle's open. A stock with no candles while the market was open did not trade that day.
func (t *Trader) judgeSession(lt store.LiveTrade, candles []upstox.Candle, day string) (store.Settlement, time.Time, bool) {
	c := onDay(candles, day)
	if len(c) == 0 || c[0].Open <= 0 {
		return store.Settlement{Reason: "not_traded"}, time.Time{}, true
	}
	r := Settle(c, c[0].T, c[0].Open, lt.Direction, t.Cfg)
	st := r.settlement()
	st.Entry, st.EntryMs = c[0].Open, c[0].T.UnixMilli()
	return st, r.ExitAt, true
}

// onDay keeps the candles of one IST day.
func onDay(candles []upstox.Candle, day string) []upstox.Candle {
	var out []upstox.Candle
	for _, c := range candles {
		if c.T.In(IST).Format(dateFmt) == day {
			out = append(out, c)
		}
	}
	return out
}

func (r Result) settlement() store.Settlement {
	st := store.Settlement{Exit: r.Exit, Reason: r.Reason, TradePct: r.Pct}
	if !r.ExitAt.IsZero() {
		st.ExitMs = r.ExitAt.UnixMilli()
	}
	return st
}

type Result struct {
	Exit   float64
	ExitAt time.Time
	Reason string  // target | stop | ambiguous | close | no_data
	Pct    float64 // signed return minus round-trip costs
}

// Settle walks the 5-minute candles that start at or after the entry. The candle holding the entry is
// skipped: its high and low may come from before the entry. A candle that reaches both the target and the
// stop counts as the stop (conservative, as in the daily evaluator). Otherwise the trade exits at the
// session's last traded price. Note: the official close is a 30-minute average; this uses the last trade. For
// F&O stocks the last trade is the closing auction, which is their official close.
func Settle(candles []upstox.Candle, entryAt time.Time, entry float64, direction string, cfg evaluator.Config) Result {
	sign := 1.0
	if direction == "down" {
		sign = -1
	}
	target := entry * (1 + sign*cfg.TargetPct/100)
	stop := entry * (1 - sign*cfg.StopPct/100)
	var last *upstox.Candle
	for i := range candles {
		c := &candles[i]
		if c.T.Before(entryAt) || !sameDay(c.T, entryAt) {
			continue
		}
		last = c
		hitT, hitS := c.High >= target, c.Low <= stop
		if sign < 0 {
			hitT, hitS = c.Low <= target, c.High >= stop
		}
		switch {
		case hitT && hitS:
			return result(entry, stop, c.T.Add(5*time.Minute), "ambiguous", sign, cfg)
		case hitS:
			return result(entry, stop, c.T.Add(5*time.Minute), "stop", sign, cfg)
		case hitT:
			return result(entry, target, c.T.Add(5*time.Minute), "target", sign, cfg)
		}
	}
	if last == nil {
		return Result{Reason: "no_data"}
	}
	return result(entry, last.Close, last.T.Add(5*time.Minute), "close", sign, cfg)
}

func result(entry, exit float64, at time.Time, reason string, sign float64, cfg evaluator.Config) Result {
	return Result{Exit: exit, ExitAt: at, Reason: reason, Pct: sign*(exit/entry-1)*100 - cfg.CostPct}
}

func sameDay(a, b time.Time) bool {
	a, b = a.In(IST), b.In(IST)
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

func minutes(t time.Time) int {
	t = t.In(IST)
	return t.Hour()*60 + t.Minute()
}

// String is for logs.
func (r Result) String() string {
	return fmt.Sprintf("%s at %.2f (%+.2f%%)", r.Reason, r.Exit, r.Pct)
}

// History is what NextOpen needs (upstox.Client).
type History interface {
	QuoteISIN(ctx context.Context, isin string) (upstox.Quote, error)
	Daily(ctx context.Context, key, from, to string) ([]upstox.Candle, error)
}

// EntryDay is the first calendar day whose session a next-open paper trade (D-098) can enter: the filing
// day for a filing before 09:15 IST, else the day after (as evaluator.Evaluate picks the entry bar).
func EntryDay(filed time.Time) time.Time {
	f := filed.In(IST)
	d := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, IST)
	if minutes(f) >= 9*60+15 {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// NextOpen finds the entry price of a next-open paper trade: the open of the first session from EntryDay
// on. exact is false when that session has not opened yet (or cannot be told apart from a later one): the
// price is then the latest traded price, an estimate of the entry.
func NextOpen(ctx context.Context, m History, isin string, filed, now time.Time) (price float64, exact bool, err error) {
	q, err := m.QuoteISIN(ctx, isin)
	if err != nil {
		return 0, false, err
	}
	const day = "2006-01-02"
	first := EntryDay(filed)
	n := now.In(IST)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, IST)
	if first.Before(today) {
		// A past session, if there was one: Daily covers finished days only.
		cs, err := m.Daily(ctx, q.Key, first.Format(day), today.AddDate(0, 0, -1).Format(day))
		if err == nil && len(cs) > 0 && cs[0].Open > 0 {
			return cs[0].Open, true, nil
		}
		// Upstox publishes a past session late (D-101), and an exchange holiday looks the same: only
		// weekend days in between prove today's session is the first one.
		for d := first; d.Before(today); d = d.AddDate(0, 0, 1) {
			if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
				return q.Last, false, nil
			}
		}
	}
	if !first.After(today) && !q.TradeTime.IsZero() && q.Open > 0 {
		tt := q.TradeTime.In(IST)
		if tt.Format(day) == today.Format(day) && minutes(tt) >= 9*60+15 {
			return q.Open, true, nil
		}
	}
	return q.Last, false, nil
}
