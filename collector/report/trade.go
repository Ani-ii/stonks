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
