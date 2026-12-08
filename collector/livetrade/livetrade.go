// Package livetrade runs live paper trades for alerts sent during market hours (D-101). Entry is the Upstox
// live price when the alert goes out; the exit is the profit target, the stop-loss or the same day's close,
// judged on 5-minute candles after the entry. Paper only: no order is ever placed (the Upstox token is
// read-only and cannot trade).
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

type Store interface {
	ISINFor(ctx context.Context, isin, symbol, scrip string) (string, error)
	OpenLiveTrade(ctx context.Context, t store.LiveTrade) error
	UnsettledLiveTrades(ctx context.Context) ([]store.LiveTrade, error)
	SettleLiveTrade(ctx context.Context, signalID int64, exitPrice float64, exitMs int64, reason string, tradePct float64, resultMsgID int64, now time.Time) error
}

type Market interface {
	QuoteISIN(ctx context.Context, isin string) (upstox.Quote, error)
	Intraday(ctx context.Context, key string, minutes int) ([]upstox.Candle, error)
	Minutes(ctx context.Context, key string, minutes int, from, to string) ([]upstox.Candle, error)
}

// Chats is notify.Router.
type Chats interface {
	Trade(ctx context.Context, text string) (id int64, chatID string, ok bool, err error)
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

// Open posts a live entry for an UP/DOWN alert sent in market hours, if a fresh live price exists.
func (t *Trader) Open(ctx context.Context, signalID int64, a announce.Announcement, direction string) {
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
	id, chatID, ok, err := t.N.Trade(ctx, text)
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

// SettleDue judges every open live trade whose session has closed and replies with the result.
func (t *Trader) SettleDue(ctx context.Context) {
	trades, err := t.S.UnsettledLiveTrades(ctx)
	if err != nil {
		t.Log.Printf("ERROR reading live trades: %v", err)
		return
	}
	now := t.Now()
	for _, lt := range trades {
		entryAt := time.UnixMilli(lt.EntryMs).In(IST)
		day := entryAt.Format("2006-01-02")
		closeAt := time.Date(entryAt.Year(), entryAt.Month(), entryAt.Day(), 15, 35, 0, 0, IST)
		if now.Before(closeAt) {
			continue
		}
		var candles []upstox.Candle
		if now.In(IST).Format("2006-01-02") == day {
			candles, err = t.M.Intraday(ctx, lt.InstrumentKey, 5)
		} else {
			candles, err = t.M.Minutes(ctx, lt.InstrumentKey, 5, day, day)
		}
		if err != nil {
			t.Log.Printf("live trade #%d: candles: %v (will retry)", lt.SignalID, err)
			continue
		}
		r := Settle(candles, entryAt, lt.EntryPrice, lt.Direction, t.Cfg)
		if r.Reason == "no_data" && now.Sub(closeAt) < 72*time.Hour {
			continue // Upstox may publish the past session later; give it three days
		}
		text := report.FormatLiveResult(lt.Company, lt.Source, lt.Direction, lt.EntryPrice, r.Exit, r.ExitAt, r.Reason, r.Pct)
		var msgID int64
		if s, found := t.N.ForChat(lt.ChatID); found {
			msgID, err = s.Reply(ctx, text, lt.MessageID)
		} else {
			msgID, err = s.Send(ctx, text)
		}
		if err != nil {
			t.Log.Printf("ERROR sending live trade result for #%d: %v", lt.SignalID, err)
			continue
		}
		if err := t.S.SettleLiveTrade(ctx, lt.SignalID, r.Exit, r.ExitAt.UnixMilli(), r.Reason, r.Pct, msgID, now); err != nil {
			t.Log.Printf("ERROR saving live trade result for #%d: %v", lt.SignalID, err)
		}
	}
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
// session's last traded price. Note: NSE's official close is a 30-minute average; this uses the last trade.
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
