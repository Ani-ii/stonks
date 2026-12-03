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
func FormatOpenTrades(open []store.OpenTrade) string {
	if len(open) == 0 {
		return "📂 No open paper trades.\nEntries are posted with after-hours UP/DOWN alerts; results follow the evening scoring run."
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
		switch t.Status {
		case "":
		case evaluator.StatusNoPrices:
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
	all, per, notTraded := agg{}, map[string]*agg{"UP": {}, "DOWN": {}}, 0
	for _, t := range closed {
		if !t.Traded {
			notTraded++
			continue
		}
		for _, a := range []*agg{&all, per[t.Direction]} {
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
