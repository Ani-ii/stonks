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
		return "📂 No open paper trades.\nAfter-hours UP/DOWN alerts enter at the next open (result after the evening scoring run); market-hours alerts enter live and exit by that day's close (D-101)."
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

// FormatTradeStats answers /stats (D-099): the record of trades posted in the trades group, then the
// all-time scorecard trades (which include signals from before the group existed).
func FormatTradeStats(closed []store.ClosedTrade, open int, card evaluator.Card) string {
	var b strings.Builder
	b.WriteString("📈 Paper trades posted here\n")
	type agg struct {
		n, wins int
		sum     float64
	}
	all, per, live, notTraded := agg{}, map[string]*agg{"UP": {}, "DOWN": {}}, agg{}, 0
	for _, t := range closed {
		if !t.Traded {
			notTraded++
			continue
		}
		group := []*agg{&all, per[t.Direction]}
		if t.Live {
			group = append(group, &live)
		}
		for _, a := range group {
			if a == nil {
				continue
			}
			a.n++
			a.sum += t.TradePct
			if t.TradePct > 0 {
				a.wins++
			}
		}
	}
	if all.n == 0 {
		b.WriteString("Closed: none yet\n")
	} else {
		fmt.Fprintf(&b, "Closed %d · won %d (%s) · avg %+.1f%% after costs\n", all.n, all.wins, pct(all.wins, all.n), all.sum/float64(all.n))
		var parts []string
		for _, d := range []string{"UP", "DOWN"} {
			if a := per[d]; a.n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d, won %s, avg %+.1f%%", sideIcon[d], a.n, pct(a.wins, a.n), a.sum/float64(a.n)))
			}
		}
		fmt.Fprintf(&b, "  %s\n", strings.Join(parts, " · "))
		if live.n > 0 {
			fmt.Fprintf(&b, "  ⚡ live intraday %d, won %s, avg %+.1f%%\n", live.n, pct(live.wins, live.n), live.sum/float64(live.n))
		}
	}
	fmt.Fprintf(&b, "Not traded: %d · Open: %d (/open)\n", notTraded, open)

	b.WriteString("\nAll scored UP/DOWN signals (all time)\n")
	trades, wins, sum := 0, 0, 0.0
	if len(card.Groups) > 0 {
		trades, wins, sum = tradeTotals(card.Groups[0])
	}
	if trades == 0 {
		b.WriteString("none yet\n")
	} else {
		fmt.Fprintf(&b, "%d trades · won %s · avg %+.1f%% after costs\n", trades, pct(wins, trades), sum/float64(trades))
	}
	if all.n < 100 && trades < 100 {
		b.WriteString("Under 100 trades: anecdotes, not evidence.")
	}
	return strings.TrimRight(b.String(), "\n")
}

// tradeTotals sums the paper trades of a scorecard group over all directions.
func tradeTotals(g evaluator.Group) (trades, wins int, sum float64) {
	for _, l := range g.ByDir {
		trades += l.Trades
		wins += l.Wins
		sum += l.SumTradePct
	}
	return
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

// FormatLiveResult is the reply under a live paper-trade entry after the close.
func FormatLiveResult(company, source, direction string, entry, exit float64, exitAt time.Time, reason string, pctAfterCosts float64) string {
	side := "BUY"
	if strings.EqualFold(direction, "down") {
		side = "SHORT"
	}
	if reason == "no_data" {
		return fmt.Sprintf("⚪ NOT JUDGED · %s %s (%s)\nNo intraday prices after the entry; not counted.", side, company, source)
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
	return fmt.Sprintf("%s · ⚡ %s %s (%s)\n%s at %s: Rs %s → Rs %s, %+.1f%% after costs",
		mark, side, company, source, how, ist.Format("15:04"), money(entry), money(exit), pctAfterCosts)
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
