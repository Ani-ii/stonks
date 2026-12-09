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
	evaluator.StatusIlliquid:    "Too little trading on the entry day to judge.",
	evaluator.StatusNotTraded:   "The stock did not trade on the entry day.",
	evaluator.StatusUnsupported: "Filed during market hours; same-day scoring is not built yet.",
}

var dirIcon = map[string]string{"UP": "🟢 UP", "DOWN": "🔴 DOWN", "NEUTRAL": "⚪ NEUTRAL"}

func icon(dir string) string {
	if s := dirIcon[strings.ToUpper(dir)]; s != "" {
		return s
	}
	return dir
}

func shortDate(d string) string {
	if t, err := time.Parse("2006-01-02", d); err == nil {
		return t.Format("02 Jan")
	}
	return d
}

// FormatVerdict is the reply under an alert once its outcome is final (layout D-097): right or wrong first,
// then what we said against what happened, then the paper trade.
func FormatVerdict(v store.VerdictRow) string {
	var b strings.Builder
	said := fmt.Sprintf("We said %s (%.0f%% confident).", strings.ToUpper(v.Direction), 100*v.Confidence)
	if v.Status != evaluator.StatusOK {
		why := statusText[v.Status]
		if why == "" {
			why = "Not scored: " + v.Status + "."
		}
		fmt.Fprintf(&b, "⚪ NOT SCORED · %s (%s)\n%s %s", v.Company, v.Source, said, why)
		return b.String()
	}
	mark := "❌ WRONG"
	if v.Hit {
		mark = "✅ RIGHT"
	}
	fmt.Fprintf(&b, "%s · %s (%s)\n", mark, v.Company, v.Source)
	var moved string
	switch strings.ToUpper(v.Label) {
	case "UP":
		moved = fmt.Sprintf("beat Nifty 50 by %.1f%%", v.ExcessTotalPct)
	case "DOWN":
		moved = fmt.Sprintf("trailed Nifty 50 by %.1f%%", -v.ExcessTotalPct)
	default:
		moved = fmt.Sprintf("moved in line with Nifty 50 (%+.1f%%)", v.ExcessTotalPct)
	}
	fmt.Fprintf(&b, "%s On %s it %s → %s\n", said, shortDate(v.EntryDate), moved, icon(v.Label))
	fmt.Fprintf(&b, "Opened %+.1f%%, then %+.1f%% from open to close", v.GapPct, v.OpenToClosePct)
	if v.ExitReason != "" && v.ExitReason != "no_trade" {
		how := map[string]string{"target": "hit its profit target", "stop": "hit its stop-loss", "close": "held to the close"}[v.ExitReason]
		if how == "" {
			how = v.ExitReason
		}
		fmt.Fprintf(&b, "\nPaper trade: %s → %+.1f%% after costs", how, v.TradePct)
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
	Card           evaluator.Card      // all-time scorecard for the model
	Trades         []store.ClosedTrade // posted paper-trade results (D-104: settled on Upstox prices)
	MaxAlertsShown int                 // 0 = 15
}

func pct(hits, n int) string {
	if n == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(hits)/float64(n))
}

// FormatDigest builds the daily summary message (layout D-097).
func FormatDigest(d Digest) string {
	limit := d.MaxAlertsShown
	if limit <= 0 {
		limit = 15
	}
	var b strings.Builder
	ist := time.FixedZone("IST", 5*3600+30*60)
	fmt.Fprintf(&b, "📊 Daily digest · %s\n\n", d.Day.In(ist).Format("Mon 02 Jan 2006"))
	dirs := map[string]int{}
	var alerts []store.DigestSignal
	for _, s := range d.Signals {
		dirs[strings.ToUpper(s.Direction)]++
		if s.Alerted {
			alerts = append(alerts, s)
		}
	}
	fmt.Fprintf(&b, "Last 24 h: %d signals (🟢 %d · 🔴 %d · ⚪ %d), %d alerts\n",
		len(d.Signals), dirs["UP"], dirs["DOWN"], dirs["NEUTRAL"], len(alerts))
	for i, s := range alerts {
		if i == limit {
			fmt.Fprintf(&b, "  … and %d more\n", len(alerts)-limit)
			break
		}
		fmt.Fprintf(&b, "  %s %s (%s) %.0f%% · %s\n", icon(s.Direction), s.Company, s.Source, 100*s.Confidence, s.Materiality)
	}
	fmt.Fprintf(&b, "Scored in 24 h: %d, called right %s\n", d.ScoredN, pct(d.ScoredHits, d.ScoredN))

	b.WriteString("\nTrack record (all time)\n")
	if len(d.Card.Groups) == 0 || d.Card.Groups[0].N == 0 {
		b.WriteString("  nothing scored yet\n")
	} else {
		g := d.Card.Groups[0]
		fmt.Fprintf(&b, "  Called right: %s of %d (guessing \"always UP\" would get %s)\n", pct(g.Hits, g.N), g.N, pct(g.Labels["UP"], g.N))
		for _, sg := range d.Card.Groups[1:3] {
			fmt.Fprintf(&b, "  %s: right %s of %d\n", capFirst(sg.Name), pct(sg.Hits, sg.N), sg.N)
		}
		if g.N < 100 {
			b.WriteString("  Under 100 scored: anecdotes, not evidence.\n")
		}
	}
	b.WriteString("\nPaper trades (as posted and settled)\n")
	r := Tally(d.Trades, d.Day.Add(-24*time.Hour).UnixMilli())
	if r.All.N == 0 {
		fmt.Fprintf(&b, "  none closed yet (not traded: %d)\n", r.NotTraded)
	} else {
		fmt.Fprintf(&b, "  Settled in 24 h: %s\n", r.Recent)
		fmt.Fprintf(&b, "  All time: %s\n", r.All)
		fmt.Fprintf(&b, "    %s\n", r.dirs())
		if r.EOD.N > 0 {
			fmt.Fprintf(&b, "    incl. %d settled on end-of-day prices (before D-104)\n", r.EOD.N)
		}
		if r.All.N < 100 {
			b.WriteString("  Under 100 trades: anecdotes, not evidence.\n")
		}
	}
	fmt.Fprintf(&b, "\n%s · experimental, not investment advice.", d.Model)
	return b.String()
}

func capFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
