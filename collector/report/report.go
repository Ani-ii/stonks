// Package report builds the text of verdict replies and the daily digest (F5, D-008, D-089). Pure
// formatting, so the wording is tested without a database or Telegram.
package report

import (
	"fmt"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/store"
)

var statusText = map[string]string{
	evaluator.StatusIlliquid:    "not scored: too little trading on the entry day",
	evaluator.StatusNotTraded:   "not scored: the stock did not trade on the entry day",
	evaluator.StatusUnsupported: "not scored: filed during market hours (intraday scoring not built yet)",
}

// FormatVerdict is the reply under an alert once its outcome is final.
func FormatVerdict(v store.VerdictRow) string {
	var b strings.Builder
	if v.Status != evaluator.StatusOK {
		why := statusText[v.Status]
		if why == "" {
			why = "not scored: " + v.Status
		}
		fmt.Fprintf(&b, "● %s (%s): %s\n", v.Company, v.Source, why)
		fmt.Fprintf(&b, "Signal was %s %.2f.", v.Direction, v.Confidence)
		return b.String()
	}
	mark := "✗ MISS"
	if v.Hit {
		mark = "✓ HIT"
	}
	fmt.Fprintf(&b, "%s  %s (%s)\n", mark, v.Company, v.Source)
	fmt.Fprintf(&b, "Signal %s %.2f · actual %s on %s: %+.2f%% vs Nifty 50\n", v.Direction, v.Confidence, v.Label, v.EntryDate, v.ExcessTotalPct)
	fmt.Fprintf(&b, "Gap at open %+.2f%%, open to close %+.2f%%", v.GapPct, v.OpenToClosePct)
	if v.ExitReason != "" && v.ExitReason != "no_trade" {
		fmt.Fprintf(&b, "\nSimulated trade: %s, %+.2f%% after costs", v.ExitReason, v.TradePct)
	}
	return b.String()
}

// Digest is everything the daily summary shows.
type Digest struct {
	Day            time.Time // the IST date the digest is for
	Model          string
	Signals        []store.DigestSignal // created in the last 24 h
	ScoredN        int                  // outcomes scored OK in the last 24 h
	ScoredHits     int
	Card           evaluator.Card // all-time scorecard for the model
	MaxAlertsShown int            // 0 = 15
}

func pct(hits, n int) string {
	if n == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(hits)/float64(n))
}

// FormatDigest builds the daily summary message.
func FormatDigest(d Digest) string {
	limit := d.MaxAlertsShown
	if limit <= 0 {
		limit = 15
	}
	var b strings.Builder
	ist := time.FixedZone("IST", 5*3600+30*60)
	fmt.Fprintf(&b, "Daily digest %s · %s\n", d.Day.In(ist).Format("Mon 02 Jan 2006"), d.Model)

	dirs := map[string]int{}
	var alerts []store.DigestSignal
	for _, s := range d.Signals {
		dirs[s.Direction]++
		if s.Alerted {
			alerts = append(alerts, s)
		}
	}
	fmt.Fprintf(&b, "Signals in 24 h: %d (UP %d, DOWN %d, NEUTRAL %d), alerts %d\n",
		len(d.Signals), dirs["UP"], dirs["DOWN"], dirs["NEUTRAL"], len(alerts))
	for i, s := range alerts {
		if i == limit {
			fmt.Fprintf(&b, "  ... and %d more\n", len(alerts)-limit)
			break
		}
		fmt.Fprintf(&b, "  %s %s (%s) %.2f %s\n", s.Direction, s.Company, s.Source, s.Confidence, s.Materiality)
	}
	fmt.Fprintf(&b, "Scored in 24 h: %d, direction hit %s\n", d.ScoredN, pct(d.ScoredHits, d.ScoredN))

	if len(d.Card.Groups) > 0 {
		g := d.Card.Groups[0]
		fmt.Fprintf(&b, "All-time headline: n=%d, model %s vs always-UP %s, profit-up %s\n",
			g.N, pct(g.Hits, g.N), pct(g.Labels["UP"], g.N), pct(g.ProfitHits, g.N))
		for _, g := range d.Card.Groups[1:3] {
			fmt.Fprintf(&b, "  %s: n=%d, model %s vs always-UP %s\n", g.Name, g.N, pct(g.Hits, g.N), pct(g.Labels["UP"], g.N))
		}
		if g.N < 100 {
			b.WriteString("Fewer than 100 scored signals: anecdotes, not evidence.\n")
		}
	}
	b.WriteString("Experimental, not investment advice.")
	return b.String()
}
