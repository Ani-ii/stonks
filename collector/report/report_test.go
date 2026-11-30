package report

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"stonks/evaluator"
	"stonks/store"
)

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Fatalf("%q lacks %q", s, p)
		}
	}
}

func TestFormatVerdict(t *testing.T) {
	hit := store.VerdictRow{Company: "PG Electroplast Limited", Source: "NSE", Direction: "UP", Confidence: 0.8, Status: "OK",
		EntryDate: "2026-10-28", Label: "UP", Hit: true, GapPct: 1.89, OpenToClosePct: 5.18, ExcessTotalPct: 7.39, ExitReason: "target", TradePct: 2.2}
	has(t, FormatVerdict(hit), "✓ HIT  PG Electroplast Limited (NSE)", "Signal UP 0.80 · actual UP on 2026-10-28: +7.39% vs Nifty 50",
		"Gap at open +1.89%, open to close +5.18%", "Simulated trade: target, +2.20% after costs")

	miss := hit
	miss.Hit, miss.Label, miss.ExcessTotalPct, miss.ExitReason, miss.TradePct = false, "DOWN", -7.71, "stop", -1.8
	has(t, FormatVerdict(miss), "✗ MISS", "actual DOWN", "-7.71%", "stop, -1.80%")

	neutral := hit
	neutral.Direction, neutral.ExitReason = "NEUTRAL", "no_trade"
	if strings.Contains(FormatVerdict(neutral), "Simulated trade") {
		t.Fatal("no_trade must not print a trade line")
	}

	ill := store.VerdictRow{Company: "Ashish Polyplast", Source: "BSE", Direction: "UP", Confidence: 0.7, Status: "ILLIQUID"}
	has(t, FormatVerdict(ill), "● Ashish Polyplast (BSE): not scored: too little trading", "Signal was UP 0.70.")
	odd := store.VerdictRow{Company: "X", Source: "BSE", Direction: "UP", Status: "SOMETHING_NEW"}
	has(t, FormatVerdict(odd), "not scored: SOMETHING_NEW")
}

func TestFormatDigest(t *testing.T) {
	var sigs []store.DigestSignal
	for i := 0; i < 18; i++ {
		sigs = append(sigs, store.DigestSignal{Company: fmt.Sprintf("Co%d Ltd", i), Source: "BSE", Direction: "UP", Confidence: 0.8, Materiality: "high", Alerted: true})
	}
	sigs = append(sigs, store.DigestSignal{Company: "Quiet Ltd", Source: "NSE", Direction: "NEUTRAL", Confidence: 0.3, Materiality: "low"})
	card := evaluator.BuildCard([]evaluator.ScoredRow{
		{SignalID: 1, CompanyKey: "a", EntryDate: "2026-11-30", Status: "OK", Bucket: "after_close", Direction: "UP", Label: "UP", Hit: true, IsResults: true},
		{SignalID: 2, CompanyKey: "b", EntryDate: "2026-11-30", Status: "OK", Bucket: "after_close", Direction: "UP", Label: "DOWN"},
	})
	d := Digest{Day: time.Date(2026, 11, 30, 23, 45, 0, 0, time.UTC), Model: "gemini:gemini-3.5-flash-lite", Signals: sigs, ScoredN: 2, ScoredHits: 1, Card: card}
	out := FormatDigest(d)
	has(t, out, "Daily digest Tue 01 Dec 2026", "Signals in 24 h: 19 (UP 18, DOWN 0, NEUTRAL 1), alerts 18",
		"UP Co0 Ltd (BSE) 0.80 high", "... and 3 more", "Scored in 24 h: 2, direction hit 50%",
		"All-time headline: n=2, model 50% vs always-UP 50%", "results filings: n=1, model 100%", "non-results filings: n=1, model 0%",
		"anecdotes", "not investment advice")
	if strings.Contains(out, "Quiet Ltd") || strings.Contains(out, "Co15 Ltd") {
		t.Fatalf("only the first 15 alerts are listed, never non-alerted signals:\n%s", out)
	}
	empty := FormatDigest(Digest{Day: d.Day, Model: "m", Card: evaluator.BuildCard(nil)})
	has(t, empty, "Signals in 24 h: 0", "Scored in 24 h: 0, direction hit n/a", "All-time headline: n=0, model n/a")
}
