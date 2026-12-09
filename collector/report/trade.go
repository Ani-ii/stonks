package report

import (
	"fmt"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/store"
)

// FormatTradeEntry is the paper-trade message posted with an UP/DOWN alert (D-098). The trade is the one the
// evaluator scores: enter at the next session's open, exit at the target, the stop-loss or the close.
func FormatTradeEntry(company, source, direction string, filed time.Time, cfg evaluator.Config) string {
	side, tgt, stp := "BUY", "+", "−"
	if strings.EqualFold(direction, "down") {
		side, tgt, stp = "SHORT", "−", "+"
	}
	ist := filed.In(time.FixedZone("IST", 5*3600+1800))
	var b strings.Builder
	fmt.Fprintf(&b, "📝 PAPER TRADE · %s %s (%s)\n", side, company, source)
	fmt.Fprintf(&b, "Enter at the next market open (filed %s IST)\n", ist.Format("02 Jan 15:04"))
	fmt.Fprintf(&b, "Target %s%.1f%% · Stop-loss %s%.1f%% · otherwise exit at that day's close\n", tgt, cfg.TargetPct, stp, cfg.StopPct)
	fmt.Fprintf(&b, "Costs %.1f%% round trip. Paper only: no real order is placed.", cfg.CostPct)
	return b.String()
}

// FormatTradeResult is the reply under the paper-trade entry once the outcome is final.
func FormatTradeResult(v store.VerdictRow) string {
	side := "BUY"
	if strings.EqualFold(v.Direction, "down") {
		side = "SHORT"
	}
	if v.Status != evaluator.StatusOK || v.ExitReason == "" || v.ExitReason == "no_trade" {
		why := statusText[v.Status]
		if why == "" {
			why = "No trade: " + v.Status + "."
		}
		return fmt.Sprintf("⚪ NOT TRADED · %s %s (%s)\n%s", side, v.Company, v.Source, why)
	}
	mark := "❌ LOSS"
	if v.TradePct > 0 {
		mark = "✅ WIN"
	}
	how := map[string]string{
		"target":    "hit the profit target",
		"stop":      "hit the stop-loss",
		"close":     "held to the close",
		"ambiguous": "touched both target and stop-loss (counted as stop-loss)",
	}[v.ExitReason]
	if how == "" {
		how = v.ExitReason
	}
	return fmt.Sprintf("%s · %s %s (%s)\n%s on %s: %s → %+.1f%% after costs",
		mark, side, v.Company, v.Source, side, shortDate(v.EntryDate), how, v.TradePct)
}

var sideIcon = map[string]string{"UP": "🟢 BUY", "DOWN": "🔴 SHORT"}

// FormatOpenTrades answers /open (D-099): posted paper trades still waiting for their result.
// When a trade's entry price is known, a second line gives entry, target and stop-loss in rupees (cfg:
// the same target/stop percentages the trades are judged with). Before a next-open trade's session opens,
// the levels are an estimate from the latest price (marked ≈).
func FormatOpenTrades(open []store.OpenTrade, cfg evaluator.Config) string {
	if len(open) == 0 {
		return "📂 No open paper trades.\nAfter-hours UP/DOWN alerts enter at the next open; market-hours alerts enter live. Both exit by that day's close, and the result is posted soon after it (D-101, D-104)."
	}
	ist := time.FixedZone("IST", 5*3600+1800)
	var b strings.Builder
	fmt.Fprintf(&b, "📂 Open paper trades: %d\n", len(open))
	for i, t := range open {
		if i == 30 {
			fmt.Fprintf(&b, "… and %d more\n", len(open)-30)
			break
		}
		state := "result after the evening scoring run"
		switch {
		case t.Live:
			state = "⚡ live, exits by today's close"
		case t.Upstox:
			state = "result after its entry day's close (~15:35)"
		case t.Status == "":
		case t.Status == evaluator.StatusNoPrices:
			state = "waiting for price files"
		default:
			state = "scored, result being posted"
		}
		side := sideIcon[t.Direction]
		if side == "" {
			side = t.Direction
		}
		fmt.Fprintf(&b, "• %s %s (%s) · posted %s · %s\n", side, t.Company, t.Source,
			time.UnixMilli(t.PostedMs).In(ist).Format("02 Jan 15:04"), state)
		if l := Levels(t.Entry, t.Direction, cfg); t.Entry > 0 {
			if t.EntryExact {
				fmt.Fprintf(&b, "   Entry ₹%s · Target ₹%s · Stop ₹%s\n", money(t.Entry), money(l.Target), money(l.Stop))
			} else {
				fmt.Fprintf(&b, "   Entry at the open (now ₹%s) · Target ≈ ₹%s · Stop ≈ ₹%s\n", money(t.Entry), money(l.Target), money(l.Stop))
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// TradeTally sums posted paper trades that were actually traded.
type TradeTally struct {
	N, Wins int
	Sum     float64
}

func (a *TradeTally) add(pct float64) {
	a.N++
	a.Sum += pct
	if pct > 0 {
		a.Wins++
	}
}

// Avg is the mean return after costs.
func (a TradeTally) Avg() float64 {
	if a.N == 0 {
		return 0
	}
	return a.Sum / float64(a.N)
}

func (a TradeTally) String() string {
	return fmt.Sprintf("%d, won %s, avg %+.1f%% after costs", a.N, pct(a.Wins, a.N), a.Avg())
}

// TradeRecord splits posted paper-trade results (D-104: settled on Upstox prices; older ones on end-of-day
// prices, EOD) into tallies. sinceMs > 0 also tallies the results posted since then.
type TradeRecord struct {
	All, Live, EOD, Recent TradeTally
	ByDir                  map[string]*TradeTally
	NotTraded              int
}

func Tally(closed []store.ClosedTrade, sinceMs int64) TradeRecord {
	r := TradeRecord{ByDir: map[string]*TradeTally{"UP": {}, "DOWN": {}}}
	for _, t := range closed {
		if !t.Traded {
			r.NotTraded++
			continue
		}
		r.All.add(t.TradePct)
		if d := r.ByDir[t.Direction]; d != nil {
			d.add(t.TradePct)
		}
		if t.Live {
			r.Live.add(t.TradePct)
		}
		if t.EOD {
			r.EOD.add(t.TradePct)
		}
		if sinceMs > 0 && t.SettledMs >= sinceMs {
			r.Recent.add(t.TradePct)
		}
	}
	return r
}

// dirs is "🟢 BUY n, won x%, avg y% · 🔴 SHORT ...".
func (r TradeRecord) dirs() string {
	var parts []string
	for _, d := range []string{"UP", "DOWN"} {
		if a := r.ByDir[d]; a.N > 0 {
			parts = append(parts, fmt.Sprintf("%s %d, won %s, avg %+.1f%%", sideIcon[d], a.N, pct(a.Wins, a.N), a.Avg()))
		}
	}
	return strings.Join(parts, " · ")
}

// FormatTradeStats answers /stats (D-099, D-104): the record of the paper trades posted in the trades
// group, as settled (on Upstox prices since D-104), then how often the calls were right against the market
// (end-of-day scoring vs Nifty 50, all time).
func FormatTradeStats(closed []store.ClosedTrade, open int, card evaluator.Card) string {
	var b strings.Builder
	b.WriteString("📈 Paper trades posted here\n")
	r := Tally(closed, 0)
	if r.All.N == 0 {
		b.WriteString("Closed: none yet\n")
	} else {
		fmt.Fprintf(&b, "Closed %d · won %d (%s) · avg %+.1f%% after costs\n", r.All.N, r.All.Wins, pct(r.All.Wins, r.All.N), r.All.Avg())
		fmt.Fprintf(&b, "  %s\n", r.dirs())
		if r.Live.N > 0 {
			fmt.Fprintf(&b, "  ⚡ live intraday %d, won %s, avg %+.1f%%\n", r.Live.N, pct(r.Live.Wins, r.Live.N), r.Live.Avg())
		}
		if r.EOD.N > 0 {
			fmt.Fprintf(&b, "  settled on end-of-day prices (before D-104) %d, won %s, avg %+.1f%%\n", r.EOD.N, pct(r.EOD.Wins, r.EOD.N), r.EOD.Avg())
		}
	}
	fmt.Fprintf(&b, "Not traded: %d · Open: %d (/open)\n", r.NotTraded, open)

	b.WriteString("\nCalls checked against the market (all time)\n")
	if len(card.Groups) == 0 || card.Groups[0].N == 0 {
		b.WriteString("none scored yet\n")
	} else {
		g := card.Groups[0]
		fmt.Fprintf(&b, "right %s of %d (always UP would get %s)\n", pct(g.Hits, g.N), g.N, pct(g.Labels["UP"], g.N))
	}
	if r.All.N < 100 {
		b.WriteString("Under 100 trades: anecdotes, not evidence.")
	}
	return strings.TrimRight(b.String(), "\n")
}

// FormatLiveEntry is the live paper-trade entry for an alert sent during market hours (D-101).
func FormatLiveEntry(company, source, direction string, entry float64, at time.Time, cfg evaluator.Config) string {
	side, tgt, stp := "BUY", "+", "−"
	if strings.EqualFold(direction, "down") {
		side, tgt, stp = "SHORT", "−", "+"
	}
	ist := at.In(time.FixedZone("IST", 5*3600+1800))
	var b strings.Builder
	fmt.Fprintf(&b, "⚡ LIVE PAPER TRADE · %s %s (%s)\n", side, company, source)
	fmt.Fprintf(&b, "Entry Rs %s at %s IST (live price at the alert)\n", money(entry), ist.Format("15:04"))
	fmt.Fprintf(&b, "Target %s%.1f%% · Stop-loss %s%.1f%% · otherwise exit at today's close\n", tgt, cfg.TargetPct, stp, cfg.StopPct)
	fmt.Fprintf(&b, "Costs %.1f%% round trip. Paper only: no real order is placed.", cfg.CostPct)
	return b.String()
}

// FormatLiveResult is the reply under a paper-trade entry settled on Upstox prices: a live trade (kind
// "live", D-101) or a next-open trade (kind "next_open", D-104).
func FormatLiveResult(kind, company, source, direction string, entry, exit float64, exitAt time.Time, reason string, pctAfterCosts float64) string {
	side := "BUY"
	if strings.EqualFold(direction, "down") {
		side = "SHORT"
	}
	tag := "⚡ "
	if kind == store.KindNextOpen {
		tag = ""
	}
	switch reason {
	case "no_data":
		return fmt.Sprintf("⚪ NOT JUDGED · %s%s %s (%s)\nNo intraday prices for the session; not counted.", tag, side, company, source)
	case "not_traded":
		return fmt.Sprintf("⚪ NOT TRADED · %s%s %s (%s)\nThe stock did not trade in the entry session; not counted.", tag, side, company, source)
	}
	mark := "❌ LOSS"
	if pctAfterCosts > 0 {
		mark = "✅ WIN"
	}
	how := map[string]string{
		"target":    "hit the profit target",
		"stop":      "hit the stop-loss",
		"ambiguous": "touched target and stop-loss in one 5-min bar (counted as stop-loss)",
		"close":     "held to the close",
	}[reason]
	if how == "" {
		how = reason
	}
	ist := exitAt.In(time.FixedZone("IST", 5*3600+1800))
	when := ist.Format("15:04")
	if kind == store.KindNextOpen {
		when = ist.Format("02 Jan 15:04") // entered at that day's open
	}
	return fmt.Sprintf("%s · %s%s %s (%s)\n%s at %s: Rs %s → Rs %s, %+.1f%% after costs",
		mark, tag, side, company, source, how, when, money(entry), money(exit), pctAfterCosts)
}

func money(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

// PriceLevels are the rupee prices at which a paper trade exits.
type PriceLevels struct{ Target, Stop float64 }

// Levels gives the target and stop-loss prices for an entry: above/below the entry for UP, the other way
// round for DOWN (a short), as livetrade.Settle and the evaluator judge them.
func Levels(entry float64, direction string, cfg evaluator.Config) PriceLevels {
	sign := 1.0
	if strings.EqualFold(direction, "down") {
		sign = -1
	}
	return PriceLevels{Target: entry * (1 + sign*cfg.TargetPct/100), Stop: entry * (1 - sign*cfg.StopPct/100)}
}
